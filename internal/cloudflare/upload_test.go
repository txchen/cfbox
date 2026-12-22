package cloudflare

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/txchen/cfbox/internal/assets"
)

func TestCompletionAcrossBuckets(t *testing.T) {
	dir := t.TempDir()
	for i := range 4 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), []byte{byte(i)}, 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, sources, err := assets.Scan(dir, "/a/")
	if err != nil {
		t.Fatal(err)
	}
	session := Session{JWT: "session"}
	for hash := range sources {
		session.Buckets = append(session.Buckets, []string{hash})
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 4 {
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"success":true,"result":{"jwt":"complete"}}`)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"success":true,"result":{}}`)
	}))
	defer srv.Close()
	client := Client{http: srv.Client(), base: srv.URL}
	jwt, err := client.Upload(session, sources)
	if err != nil || jwt != "complete" || calls.Load() != 4 {
		t.Fatalf("completion failed after %d requests: %v", calls.Load(), err)
	}
}
