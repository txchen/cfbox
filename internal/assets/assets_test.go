package assets

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lukechampine.com/blake3"
)

func TestEncode(t *testing.T) {
	dir := t.TempDir()
	for name, suffix := range map[string]string{"index.html": "html", "archive.tar.gz": "gz", "data": "", "logo.png": "png", ".hidden": ""} {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte{0, 255}, 0600); err != nil {
			t.Fatal(err)
		}
		var body bytes.Buffer
		got, err := Encode(file, &body)
		sum := blake3.Sum256([]byte("AP8=" + suffix))
		if err != nil || body.String() != "AP8=" || got != (File{fmt.Sprintf("%x", sum[:16]), 2}) {
			t.Errorf("%s: %v %s %v", name, got, body.String(), err)
		}
	}
}

func TestSizeLimit(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "big")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = f.Truncate(MaxSize + 1); err != nil {
		t.Fatal(err)
	}
	if _, err = Encode(f.Name(), io.Discard); err == nil || !strings.Contains(err.Error(), "25 MiB") {
		t.Fatalf("size error: %v", err)
	}
}

func TestIsolation(t *testing.T) {
	dir := t.TempDir()
	p, err := Normalize("g/app")
	if err != nil || p != "/g/app/" {
		t.Fatalf("%s %v", p, err)
	}
	file := File{strings.Repeat("a", 32), 1}
	l := Ledger{}
	for _, key := range []string{"/g/apple/x", "/g/app/../x"} {
		if err = l.Replace(dir, p, Manifest{key: file}); err != nil {
			t.Fatal(err)
		}
		if _, err = l.Merge(); err == nil {
			t.Fatalf("accepted %s", key)
		}
	}
	if err = l.Replace(dir, p, Manifest{p + "x": file}); err != nil {
		t.Fatal(err)
	}
	if err = l.Replace(dir, "/g/", Manifest{}); err != nil {
		t.Fatal(err)
	}
	if _, err = l.Merge(); err == nil {
		t.Fatal("accepted overlapping prefixes")
	}
}

func TestReplacePrefix(t *testing.T) {
	dir := t.TempDir()
	l := Ledger{}
	file := File{strings.Repeat("a", 32), 1}
	for _, p := range []string{"/a/", "/ab/", "/a/"} {
		if err := l.Replace(dir, p, Manifest{p + "one": file}); err != nil {
			t.Fatal(err)
		}
		staged, err := l[p].Stage()
		if err != nil {
			t.Fatal(err)
		}
		if err := l[p].Commit(staged); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = loaded.Replace(dir, "/a/", Manifest{"/a/two": file}); err != nil {
		t.Fatal(err)
	}
	got, err := loaded.Merge()
	if err != nil || !maps.Equal(got, Manifest{"/a/two": file, "/ab/one": file}) {
		t.Fatalf("merge: %v %v", got, err)
	}
}

func TestDotfileAndTextTypes(t *testing.T) {
	dir := t.TempDir()
	var hash string
	for _, name := range []string{"plain", ".json", ".txt", ".html"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("same"), 0600); err != nil {
			t.Fatal(err)
		}
		f, err := Encode(path, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if hash == "" {
			hash = f.Hash
		}
		if f.Hash != hash || ContentType(path) != "application/octet-stream" {
			t.Errorf("%s: %s, %s", name, f.Hash, ContentType(path))
		}
	}
	for name, want := range map[string]string{
		"page.html": "text/html; charset=utf-8",
		"style.css": "text/css; charset=utf-8",
		"app.js":    "text/javascript; charset=utf-8",
		"notes.txt": "text/plain; charset=utf-8",
		".app.json": "application/json",
	} {
		if got := ContentType(name); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

func TestRejectSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "entry.json")
	data := `{"version":1,"prefix":"/a/","updatedAt":"2026-01-01T00:00:00Z","files":{}}`
	if err := os.WriteFile(target, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "link.json")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, _, err := Scan(dir, "/"); err == nil {
		t.Error("scan followed a symlink")
	}
	if _, err := Load(dir); err == nil {
		t.Error("ledger followed a symlink")
	}
}
