package cloudflare

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOAuthFallback(t *testing.T) {
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "")
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("HOME", t.TempDir())

	dir := filepath.Join(root, "cloudflare", "config")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := func(exp time.Time) {
		data := fmt.Sprintf(`{"oauth_token":"test","expiration_time":%q}`, exp.UTC().Format(time.RFC3339))
		if err := os.WriteFile(filepath.Join(dir, "default.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	config(time.Now().Add(-time.Hour))
	if _, err := New("", "", "demo", ""); err == nil || !strings.Contains(err.Error(), "cf auth login") {
		t.Fatalf("expired: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/accounts" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("unexpected account lookup")
		}
		fmt.Fprint(w, `{"success":true,"result":[{"id":"single"}]}`)
	}))
	defer srv.Close()
	config(time.Now().Add(time.Hour))
	c, err := New(srv.URL, "", "demo", "")
	if err != nil || !strings.HasSuffix(c.base, "/accounts/single/workers") {
		t.Fatalf("account discovery: %v", err)
	}
}

func TestDirectoryProfile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	dir := filepath.Join(root, "cloudflare")
	child := filepath.Join(root, "repo", "src")
	for _, d := range []string{filepath.Join(dir, "profiles"), filepath.Join(dir, "config"), child} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(child)
	wd, err := filepath.EvalSymlinks(child)
	if err != nil {
		t.Fatal(err)
	}
	bindings := filepath.Join(dir, "profiles", "directory-bindings.json")
	bind := func(name string) {
		data, err := json.Marshal(map[string]string{filepath.Dir(filepath.Dir(wd)): "outer", filepath.Dir(wd): name, wd[:len(wd)-1]: "partial"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bindings, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	bind("demo-A_2")
	data := `{"oauth_token":"bound","expiration_time":"2099-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "config", "demo-A_2.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if token, err := credentials(""); err != nil || token != "bound" {
		t.Fatalf("nearest profile: %v", err)
	}
	t.Run("symlinked PWD", func(t *testing.T) {
		link := filepath.Join(root, "alias")
		if err := os.Symlink(wd, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Setenv("PWD", link)
		if token, err := credentials(""); err != nil || token != "bound" {
			t.Fatalf("profile through symlink: %v", err)
		}
	})
	bind("../outside")
	if _, err := credentials(""); err == nil || !strings.Contains(err.Error(), "profile name") {
		t.Fatalf("invalid binding: %v", err)
	}
	t.Setenv("CLOUDFLARE_API_TOKEN", "override")
	if token, err := credentials(""); err != nil || token != "override" {
		t.Fatalf("token override: %v", err)
	}
}

func TestProfileNames(t *testing.T) {
	for _, name := range []string{"", "..", "a/b", `a\b`, "a.b", "a b", "DEFAULT", "Staging"} {
		if ValidateProfile(name) == nil {
			t.Errorf("accepted %q", name)
		}
	}
	if err := ValidateProfile("default"); err != nil {
		t.Fatal(err)
	}
}

func TestEncryptedProfile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	dir := filepath.Join(root, "cloudflare", "config")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "team.enc"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, err := credentials("team")
	for _, want := range []string{"team", "keyring-encrypted", "CLOUDFLARE_API_TOKEN", "cf auth login --no-use-keyring", "cf auth create team"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q in encrypted profile error: %v", want, err)
		}
	}
}
