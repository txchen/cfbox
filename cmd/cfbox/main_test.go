package main

import (
	"encoding/json"
	"fmt"
	"io"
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
