package cloudflare

import (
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
	if _, err := New("", "", "demo"); err == nil || !strings.Contains(err.Error(), "cf auth login") {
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
	c, err := New(srv.URL, "", "demo")
	if err != nil || !strings.HasSuffix(c.base, "/accounts/single/workers") {
		t.Fatalf("account discovery: %v", err)
	}
}
