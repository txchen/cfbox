package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/txchen/cfbox/internal/assets"
)

const (
	sessionPath = "POST /accounts/example/workers/scripts/demo/assets-upload-session"
	uploadPath  = "POST /accounts/example/workers/assets/upload?base64=true"
	deployPath  = "PUT /accounts/example/workers/scripts/demo"
	routePath   = "POST /accounts/example/workers/scripts/demo/subdomain"
)

func invoke(t *testing.T, dir string, handler http.HandlerFunc, args ...string) error {
	t.Helper()
	t.Setenv("CLOUDFLARE_API_TOKEN", "test")
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "example")
	srv := httptest.NewServer(handler)
	defer srv.Close()
	return run(append(args, "--ledger", dir, "--worker", "demo"), srv.URL)
}

func write(t *testing.T, dir, name, data string) string {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func manifest(t *testing.T, r *http.Request) assets.Manifest {
	var body struct{ Manifest assets.Manifest }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Error(err)
	}
	return body.Manifest
}

func TestFirstRootSyncUpload(t *testing.T) {
	local, ledger := t.TempDir(), filepath.Join(t.TempDir(), "ledger")
	write(t, local, "game.wasm", "abc")
	write(t, local, "cached.js", "abc")
	var attempts, deployed atomic.Int32
	files, _, err := assets.Scan(local, "/")
	if err != nil {
		t.Fatal(err)
	}
	hash := files["/game.wasm"].Hash
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case sessionPath:
			if m := manifest(t, r); len(m) != 2 || m["/game.wasm"].Hash != hash {
				t.Error("incomplete manifest")
			}
			fmt.Fprintf(w, `{"success":true,"result":{"jwt":"session","buckets":[[%q]]}}`, hash)
		case uploadPath:
			if r.Header.Get("Authorization") != "Bearer session" {
				t.Error("wrong upload authorization")
			}
			if attempts.Add(1) == 1 {
				w.WriteHeader(429)
				return
			}
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			part, err := reader.NextPart()
			if err != nil {
				t.Error(err)
				return
			}
			body, err := io.ReadAll(part)
			if err != nil || part.FormName() != hash || part.FileName() != hash || part.Header.Get("Content-Type") != "application/wasm" || string(body) != "YWJj" {
				t.Error("incorrect multipart file")
			}
			if _, err = reader.NextPart(); err != io.EOF {
				t.Error("unexpected extra part")
			}
			w.WriteHeader(201)
			fmt.Fprint(w, `{"success":true,"result":{"jwt":"complete"}}`)
		case deployPath:
			deployed.Add(1)
			if r.Header.Get("Authorization") != "Bearer test" || !strings.Contains(r.FormValue("metadata"), `"jwt":"complete"`) || len(r.MultipartForm.File) != 0 {
				t.Error("invalid assets-only deployment")
			}
			fmt.Fprint(w, `{"success":true}`)
		default:
			t.Error("unexpected request")
		}
	}
	if err = invoke(t, ledger, handler, "sync", "--prefix", "/", "--dir", local); err != nil {
		t.Fatal(err)
	}
	l, err := assets.Load(ledger)
	if err != nil || len(l["/"].Files) != 2 || attempts.Load() != 2 || deployed.Load() != 1 {
		t.Fatalf("unexpected sync result: %v", err)
	}
}

func seed(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	l := assets.Ledger{}
	f := assets.File{Hash: strings.Repeat("a", 32), Size: 1}
	if err := l.Replace(dir, "/a/", assets.Manifest{"/a/x": f, "/a/y": f}); err != nil {
		t.Fatal(err)
	}
	staged, err := l["/a/"].Stage()
	if err != nil {
		t.Fatal(err)
	}
	if err := l["/a/"].Commit(staged); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestMissingHashStopsAllUploads(t *testing.T) {
	dir, local := seed(t), t.TempDir()
	write(t, local, "z", "abc")
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path != sessionPath {
			t.Error("unexpected upload or deploy")
			return
		}
		m := manifest(t, r)
		buckets := [][]string{{m["/a/x"].Hash}}
		if f, ok := m["/b/z"]; ok {
			buckets = append([][]string{{f.Hash}}, buckets...)
		}
		json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"jwt": "session", "buckets": buckets}})
	}
	for _, args := range [][]string{{"sync", "--prefix", "b", "--dir", local}, {"check"}, {"apply"}} {
		err := invoke(t, dir, handler, args...)
		if err == nil || !strings.Contains(err.Error(), "/a/ /a/x") || !strings.Contains(err.Error(), "/a/ /a/y") {
			t.Errorf("%s: %v", args[0], err)
		}
	}
	l, err := assets.Load(dir)
	if err != nil || len(l) != 1 {
		t.Fatal("ledger changed")
	}
}

func TestCheckApplyRemove(t *testing.T) {
	dir := seed(t)
	script := write(t, t.TempDir(), "worker.mjs", "export default {}")
	for _, cmd := range []string{"check", "apply", "remove"} {
		args := []string{cmd}
		if cmd == "apply" {
			args = append(args, "--script", script, "--no-workers-dev", "--run-worker-first")
		}
		if cmd == "remove" {
			args = append(args, "--prefix", "a")
		}
		var calls atomic.Int32
		err := invoke(t, dir, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			switch r.Method + " " + r.URL.Path {
			case sessionPath:
				m := manifest(t, r)
				if m == nil || (len(m) == 0) != (cmd == "remove") {
					t.Errorf("wrong %s manifest", cmd)
				}
				fmt.Fprint(w, `{"success":true,"result":{"buckets":[],"jwt":"reuse"}}`)
			case deployPath:
				meta := r.FormValue("metadata")
				if !strings.Contains(meta, `"jwt":"reuse"`) {
					t.Error("missing completion token")
				}
				if cmd == "apply" && (!strings.Contains(meta, `"name":"ASSETS"`) || !strings.Contains(meta, `"run_worker_first":true`) || len(r.MultipartForm.File["worker.mjs"]) != 1) {
					t.Error("script metadata or file missing")
				}
				fmt.Fprint(w, `{"success":true}`)
			case routePath:
				body, _ := io.ReadAll(r.Body)
				if string(body) != `{"enabled":false,"previews_enabled":false}` {
					t.Error("incorrect routing")
				}
				fmt.Fprint(w, `{"success":true}`)
			default:
				t.Error("unexpected request")
			}
		}, args...)
		if err != nil || calls.Load() != map[string]int32{"check": 1, "apply": 3, "remove": 2}[cmd] {
			t.Fatalf("%s: %v (%d calls)", cmd, err, calls.Load())
		}
	}
	l, err := assets.Load(dir)
	if err != nil || len(l) != 0 {
		t.Fatal("ledger file not deleted")
	}
}

func TestDryRunAndDeployFailure(t *testing.T) {
	dir := seed(t)
	local := t.TempDir()
	write(t, local, "new", "new")
	args := []string{"sync", "--dir", local, "--prefix", "a"}
	if err := invoke(t, dir, func(http.ResponseWriter, *http.Request) { t.Error("dry run contacted API") }, append(args, "--dry-run")...); err != nil {
		t.Fatal(err)
	}
	for _, command := range [][]string{args, {"remove", "--prefix", "a"}} {
		err := invoke(t, dir, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "PUT" {
				w.WriteHeader(400)
				return
			}
			fmt.Fprint(w, `{"success":true,"result":{"buckets":[],"jwt":"reuse"}}`)
		}, command...)
		if err == nil || !strings.Contains(err.Error(), "400") {
			t.Fatalf("expected deploy failure: %v", err)
		}
		l, err := assets.Load(dir)
		if err != nil || len(l["/a/"].Files) != 2 {
			t.Fatal("ledger changed")
		}
	}
}

func TestChangedAfterScan(t *testing.T) {
	local := t.TempDir()
	path := write(t, local, "app.js", "old")
	err := invoke(t, t.TempDir(), func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path != sessionPath {
			t.Error("unexpected upload or deployment")
			return
		}
		hash := manifest(t, r)["/a/app.js"].Hash
		if err := os.WriteFile(path, []byte("new"), 0600); err != nil {
			t.Error(err)
		}
		fmt.Fprintf(w, `{"success":true,"result":{"jwt":"session","buckets":[[%q]]}}`, hash)
	}, "sync", "--prefix", "a", "--dir", local)
	if err == nil || !strings.Contains(err.Error(), "changed since scan") {
		t.Fatalf("expected changed file error, got %v", err)
	}
}

func TestRoutingFailureAfterDeployment(t *testing.T) {
	dir, local := t.TempDir(), t.TempDir()
	write(t, local, "x", "abc")
	var deployed atomic.Bool
	err := invoke(t, dir, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case sessionPath:
			fmt.Fprint(w, `{"success":true,"result":{"buckets":[],"jwt":"reuse"}}`)
		case deployPath:
			deployed.Store(true)
			fmt.Fprint(w, `{"success":true}`)
		case routePath:
			if !deployed.Load() {
				t.Error("routing changed before deployment")
			}
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Error("unexpected request")
		}
	}, "sync", "--prefix", "a", "--dir", local, "--no-workers-dev")
	if err == nil || !strings.Contains(err.Error(), "deployed but disabling workers.dev failed") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected routing failure, got %v", err)
	}
	l, err := assets.Load(dir)
	if err != nil || l["/a/"].Files["/a/x"].Size != 3 {
		t.Fatalf("deployed ledger missing: %v", err)
	}
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()
	var buf bytes.Buffer
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(&buf, r)
		done <- err
	}()
	runErr := fn()
	w.Close()
	copyErr := <-done
	r.Close()
	if copyErr != nil {
		t.Fatal(copyErr)
	}
	return buf.String(), runErr
}

func seedEntry(t *testing.T, dir, prefix string, files assets.Manifest) {
	t.Helper()
	l := assets.Ledger{}
	if err := l.Replace(dir, prefix, files); err != nil {
		t.Fatal(err)
	}
	staged, err := l[prefix].Stage()
	if err != nil {
		t.Fatal(err)
	}
	if err := l[prefix].Commit(staged); err != nil {
		t.Fatal(err)
	}
}

func TestOverlaySync(t *testing.T) {
	dir, local := t.TempDir(), t.TempDir()
	keep := assets.File{Hash: strings.Repeat("1", 32), Size: 4}
	oldUpdate := assets.File{Hash: strings.Repeat("2", 32), Size: 3}
	other := assets.File{Hash: strings.Repeat("3", 32), Size: 5}

	samePath := write(t, local, "same.txt", "same")
	same, err := assets.Encode(samePath, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	write(t, local, "update.txt", "new")
	write(t, local, "added.txt", "add")

	seedEntry(t, dir, "/a/", assets.Manifest{
		"/a/keep.txt":   keep,
		"/a/same.txt":   same,
		"/a/update.txt": oldUpdate,
	})
	seedEntry(t, dir, "/b/", assets.Manifest{
		"/b/other.txt": other,
	})
	beforeB, err := os.ReadFile(filepath.Join(dir, "b.json"))
	if err != nil {
		t.Fatal(err)
	}

	scanned, _, err := assets.Scan(local, "/a/")
	if err != nil {
		t.Fatal(err)
	}
	newUpdate := scanned["/a/update.txt"]
	added := scanned["/a/added.txt"]
	wantManifest := assets.Manifest{
		"/a/keep.txt":   keep,
		"/a/same.txt":   same,
		"/a/update.txt": newUpdate,
		"/a/added.txt":  added,
		"/b/other.txt":  other,
	}

	var uploads, deploys atomic.Int32
	uploaded := map[string]string{}
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case sessionPath:
			if got := manifest(t, r); !maps.Equal(got, wantManifest) {
				t.Errorf("manifest = %v, want %v", got, wantManifest)
			}
			fmt.Fprintf(w, `{"success":true,"result":{"jwt":"session","buckets":[[%q,%q]]}}`, newUpdate.Hash, added.Hash)
		case uploadPath:
			uploads.Add(1)
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			for {
				part, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Error(err)
					return
				}
				body, err := io.ReadAll(part)
				if err != nil {
					t.Error(err)
					return
				}
				if part.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
					t.Errorf("unexpected content-type %q", part.Header.Get("Content-Type"))
				}
				uploaded[part.FormName()] = string(body)
			}
			w.WriteHeader(201)
			fmt.Fprint(w, `{"success":true,"result":{"jwt":"complete"}}`)
		case deployPath:
			deploys.Add(1)
			if !strings.Contains(r.FormValue("metadata"), `"jwt":"complete"`) {
				t.Error("missing completion token")
			}
			fmt.Fprint(w, `{"success":true}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.RequestURI())
		}
	}

	out, err := captureStdout(t, func() error {
		return invoke(t, dir, handler, "sync", "--prefix", "a", "--dir", local, "--overlay")
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "/a/ +1 / ~1 / -0\n") {
		t.Fatalf("unexpected diff output: %q", out)
	}
	if uploads.Load() != 1 || deploys.Load() != 1 {
		t.Fatalf("uploads=%d deploys=%d", uploads.Load(), deploys.Load())
	}
	wantUploaded := map[string]string{
		newUpdate.Hash: "bmV3",
		added.Hash:     "YWRk",
	}
	if !maps.Equal(uploaded, wantUploaded) {
		t.Fatalf("uploaded = %v, want %v", uploaded, wantUploaded)
	}

	rawA, err := os.ReadFile(filepath.Join(dir, "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	var entryA assets.Entry
	if err := json.Unmarshal(rawA, &entryA); err != nil {
		t.Fatal(err)
	}
	wantA := assets.Manifest{
		"/a/keep.txt":   keep,
		"/a/same.txt":   same,
		"/a/update.txt": newUpdate,
		"/a/added.txt":  added,
	}
	if entryA.Prefix != "/a/" || !maps.Equal(entryA.Files, wantA) {
		t.Fatalf("committed a.json = %+v, want files %v", entryA, wantA)
	}
	afterB, err := os.ReadFile(filepath.Join(dir, "b.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeB, afterB) {
		t.Fatal("unrelated prefix ledger changed")
	}
	l, err := assets.Load(dir)
	if err != nil || len(l) != 2 || !maps.Equal(l["/a/"].Files, wantA) || !maps.Equal(l["/b/"].Files, assets.Manifest{"/b/other.txt": other}) {
		t.Fatalf("loaded ledger mismatch: %v %+v", err, l)
	}
}

func TestOverlayDryRun(t *testing.T) {
	dir, local := t.TempDir(), t.TempDir()
	keep := assets.File{Hash: strings.Repeat("1", 32), Size: 4}
	oldUpdate := assets.File{Hash: strings.Repeat("2", 32), Size: 3}

	samePath := write(t, local, "same.txt", "same")
	same, err := assets.Encode(samePath, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	write(t, local, "update.txt", "new")
	write(t, local, "added.txt", "add")

	seedEntry(t, dir, "/a/", assets.Manifest{
		"/a/keep.txt":   keep,
		"/a/same.txt":   same,
		"/a/update.txt": oldUpdate,
	})
	before, err := os.ReadFile(filepath.Join(dir, "a.json"))
	if err != nil {
		t.Fatal(err)
	}

	out, err := captureStdout(t, func() error {
		return invoke(t, dir, func(http.ResponseWriter, *http.Request) {
			t.Error("dry run contacted API")
		}, "sync", "--prefix", "a", "--dir", local, "--overlay", "--dry-run")
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "/a/ +1 / ~1 / -0\n") {
		t.Fatalf("unexpected dry-run diff: %q", out)
	}
	after, err := os.ReadFile(filepath.Join(dir, "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("dry run modified ledger")
	}
}

func TestOverlayUnknownPrefix(t *testing.T) {
	dir, local := seed(t), t.TempDir()
	write(t, local, "new.txt", "abc")

	err := invoke(t, dir, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected API call")
	}, "sync", "--prefix", "b", "--dir", local, "--overlay")
	if err == nil || !strings.Contains(err.Error(), "unknown prefix /b/") {
		t.Fatalf("expected unknown prefix error, got %v", err)
	}
	l, err := assets.Load(dir)
	if err != nil || len(l) != 1 || len(l["/a/"].Files) != 2 {
		t.Fatalf("ledger changed: %v %+v", err, l)
	}

	missing := filepath.Join(t.TempDir(), "missing")
	err = invoke(t, missing, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected API call")
	}, "sync", "--prefix", "a", "--dir", local, "--overlay")
	if err == nil || !strings.Contains(err.Error(), "unknown prefix /a/") {
		t.Fatalf("expected unknown prefix error for missing ledger dir, got %v", err)
	}
	if _, statErr := os.Stat(missing); !os.IsNotExist(statErr) {
		t.Fatalf("missing ledger dir should not be created: %v", statErr)
	}

	for _, cmd := range []string{"check", "apply", "remove"} {
		if err := run([]string{cmd, "--overlay"}, ""); err == nil || !strings.Contains(err.Error(), "overlay") {
			t.Errorf("%s accepted --overlay: %v", cmd, err)
		}
	}
}

func TestOverlayMissingRetainedHash(t *testing.T) {
	dir, local := t.TempDir(), t.TempDir()
	keep := assets.File{Hash: strings.Repeat("1", 32), Size: 4}
	oldUpdate := assets.File{Hash: strings.Repeat("2", 32), Size: 3}
	seedEntry(t, dir, "/a/", assets.Manifest{
		"/a/keep.txt":   keep,
		"/a/update.txt": oldUpdate,
	})
	before, err := os.ReadFile(filepath.Join(dir, "a.json"))
	if err != nil {
		t.Fatal(err)
	}

	write(t, local, "update.txt", "new")
	write(t, local, "added.txt", "add")

	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path != sessionPath {
			t.Errorf("unexpected upload or deploy: %s %s", r.Method, r.URL.Path)
			return
		}
		m := manifest(t, r)
		buckets := [][]string{{m["/a/added.txt"].Hash, m["/a/keep.txt"].Hash}}
		json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"result":  map[string]any{"jwt": "session", "buckets": buckets},
		})
	}

	err = invoke(t, dir, handler, "sync", "--prefix", "a", "--dir", local, "--overlay")
	if err == nil || !strings.Contains(err.Error(), "/a/ /a/keep.txt") || !strings.Contains(err.Error(), keep.Hash) {
		t.Fatalf("expected missing retained hash error, got %v", err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("ledger changed after preflight failure")
	}
}
