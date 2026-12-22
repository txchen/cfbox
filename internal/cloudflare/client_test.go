package cloudflare

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMalformedSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/partial" {
			fmt.Fprint(w, `{"success":true,`)
			return
		}
		fmt.Fprint(w, "<html>")
	}))
	defer srv.Close()
	c := Client{base: srv.URL, http: srv.Client()}
	var syntax *json.SyntaxError
	_, err := c.request("GET", "/invalid", "test", "", nil, nil)
	if !errors.As(err, &syntax) || !strings.HasPrefix(err.Error(), "GET /invalid: ") {
		t.Errorf("invalid response: %v", err)
	}
	_, err = c.request("GET", "/partial", "test", "", nil, nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.HasPrefix(err.Error(), "GET /partial: ") {
		t.Errorf("truncated response: %v", err)
	}
}

func TestRedactBearerTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, `{"errors":[{"code":1,"message":"rejected %s and account"}]}`, r.Header.Get("Authorization"))
	}))
	defer srv.Close()
	c := Client{base: srv.URL, http: srv.Client()}
	_, err := c.request("POST", "/upload", "session", "", nil, nil)
	if err == nil || !strings.HasSuffix(err.Error(), "(1) rejected Bearer [redacted] and account") {
		t.Fatalf("incorrect redaction with empty client token: %v", err)
	}
	c.token = "account"
	_, err = c.request("POST", "/upload", "session", "", nil, nil)
	if err == nil || !strings.HasSuffix(err.Error(), "(1) rejected Bearer [redacted] and [redacted]") {
		t.Fatalf("incorrect redaction: %v", err)
	}
}
