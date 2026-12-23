package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const fullConfig = `{
 "worker":"demo","ledger":"state","accountId":"example","profile":"project",
 "script":"worker.mjs","compatibilityDate":"2025-12-01","htmlHandling":"none",
 "notFoundHandling":"404-page","runWorkerFirst":true,"noWorkersDev":true
}`

func TestCheckProjectPrecedence(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	t.Setenv("XDG_CONFIG_HOME", root)
	profiles := filepath.Join(root, "cloudflare", "config")
	for _, dir := range []string{"state", profiles, filepath.Join(root, "cloudflare", "profiles")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// The deployment script deliberately doesn't exist. Check only needs the ledger.
	write(t, root, "cfbox.json", fullConfig)
	write(t, filepath.Join(root, "cloudflare", "profiles"), "directory-bindings.json", fmt.Sprintf(`{%q:"bound"}`, root))
	for _, tc := range []struct {
		name, env, account, profile string
		args                        []string
	}{
		{"config", "", "example", "project", nil},
		{"environment", "env", "env-account", "env", nil},
		{"flags", "env", "flag-account", "flag", []string{"--profile", "flag", "--account-id", "flag-account"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLOUDFLARE_ACCOUNT_ID", "")
			if tc.env != "" {
				t.Setenv("CLOUDFLARE_ACCOUNT_ID", "env-account")
			}
			t.Setenv("CLOUDFLARE_AUTH_PROFILE", tc.env)
			write(t, profiles, tc.profile+".json", fmt.Sprintf(`{"oauth_token":%q,"expiration_time":"2099-01-01T00:00:00Z"}`, tc.profile))
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method+" "+r.URL.Path != strings.Replace(sessionPath, "example", tc.account, 1) || r.Header.Get("Authorization") != "Bearer "+tc.profile {
					t.Error("wrong account, worker or profile")
				}
				fmt.Fprint(w, `{"success":true,"result":{"buckets":[],"jwt":"reuse"}}`)
			}))
			defer srv.Close()
			if err := run(append([]string{"check"}, tc.args...), srv.URL); err != nil || calls.Load() != 1 {
				t.Fatalf("check: %v (%d requests)", err, calls.Load())
			}
		})
	}
}

func TestExplicitConfigPathsAndOverrides(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("CLOUDFLARE_API_TOKEN", "test")
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "")
	t.Setenv("CLOUDFLARE_AUTH_PROFILE", "")
	write(t, ".", "cfbox.json", "invalid")
	if err := os.MkdirAll(filepath.Join("project", "state"), 0700); err != nil {
		t.Fatal(err)
	}
	config := write(t, "project", "settings.json", fullConfig)
	write(t, "project", "worker.mjs", "configured")
	write(t, ".", "local.mjs", "local")
	if err := os.Mkdir("local-state", 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		script string
		routes int32
		args   []string
	}{
		{"configured", 1, nil},
		{"local", 0, []string{"--ledger", "local-state", "--script", "local.mjs", "--run-worker-first=false", "--no-workers-dev=false"}},
	} {
		t.Run(tc.script, func(t *testing.T) {
			var deploys, routes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case sessionPath:
					fmt.Fprint(w, `{"success":true,"result":{"buckets":[],"jwt":"reuse"}}`)
				case deployPath:
					deploys.Add(1)
					meta := r.FormValue("metadata")
					for _, part := range []string{`"compatibility_date":"2025-12-01"`, `"html_handling":"none"`, `"not_found_handling":"404-page"`} {
						if !strings.Contains(meta, part) {
							t.Errorf("missing %s", part)
						}
					}
					if strings.Contains(meta, `"run_worker_first":true`) != (tc.args == nil) {
						t.Error("wrong run_worker_first")
					}
					file, _, err := r.FormFile("worker.mjs")
					if err != nil {
						t.Error(err)
						return
					}
					defer file.Close()
					data, err := io.ReadAll(file)
					if err != nil || string(data) != tc.script {
						t.Error("wrong script")
					}
					fmt.Fprint(w, `{"success":true}`)
				case routePath:
					routes.Add(1)
					fmt.Fprint(w, `{"success":true}`)
				default:
					t.Error("unexpected request")
				}
			}))
			defer srv.Close()
			err := run(append([]string{"apply", "--config", config}, tc.args...), srv.URL)
			if err != nil || deploys.Load() != 1 || routes.Load() != tc.routes {
				t.Fatalf("apply: %v (%d deploys, %d routes)", err, deploys.Load(), routes.Load())
			}
		})
	}
}

func TestInvalidProjectConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := run([]string{"check", "--config", "cfbox.json"}, ""); !os.IsNotExist(err) {
		t.Fatalf("missing explicit config: %v", err)
	}
	for _, data := range []string{`{"apiToken":"hidden"}`, `{"wroker":"demo"}`, `{} {}`, `{} !`, `null`} {
		write(t, ".", "cfbox.json", data)
		if err := run([]string{"check"}, ""); err == nil || !strings.Contains(err.Error(), "cfbox.json") || strings.Contains(err.Error(), "hidden") {
			t.Fatalf("invalid config: %v", err)
		}
	}
	t.Setenv("CLOUDFLARE_AUTH_PROFILE", "")
	write(t, ".", "cfbox.json", `{"profile":""}`)
	for _, args := range [][]string{{"check"}, {"check", "--profile="}, {"check", "--profile", "../bad"}} {
		if err := run(args, ""); err == nil || !strings.Contains(err.Error(), "profile name") {
			t.Fatalf("invalid profile: %v", err)
		}
	}
}
