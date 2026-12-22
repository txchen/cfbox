package cloudflare

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/txchen/cfbox/internal/assets"
)

const API = "https://api.cloudflare.com/client/v4"

type Client struct {
	base, script, token string
	http                *http.Client
}

var identifier = regexp.MustCompile("^[A-Za-z0-9_-]+$")

func New(base, account, worker string) (*Client, error) {
	token, err := credentials()
	if err != nil {
		return nil, err
	}
	c := &Client{base: base, token: token, http: &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if account == "" {
		account = os.Getenv("CLOUDFLARE_ACCOUNT_ID")
	}
	if account == "" {
		var accounts []struct {
			ID string `json:"id"`
		}
		if _, err = c.request("GET", "/accounts", token, "", nil, &accounts); err != nil {
			return nil, err
		}
		if len(accounts) != 1 {
			return nil, errors.New("specify --account-id or CLOUDFLARE_ACCOUNT_ID to select one account")
		}
		account = accounts[0].ID
	}
	if !identifier.MatchString(account) || !identifier.MatchString(worker) {
		return nil, errors.New("invalid account or worker name")
	}
	c.base += "/accounts/" + account + "/workers"
	c.script = "/scripts/" + worker
	return c, nil
}

func (c *Client) request(method, path, token, contentType string, body []byte, result any) (int, error) {
	req, err := http.NewRequest(method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var envelope struct {
		Success bool
		Result  json.RawMessage
		Errors  []struct {
			Code    int
			Message string
		}
	}
	err = json.NewDecoder(resp.Body).Decode(&envelope)
	status := resp.StatusCode
	if status/100 == 2 && err != nil {
		return status, fmt.Errorf("%s %s: %w", method, path, err)
	}
	if status/100 != 2 || !envelope.Success {
		detail := ""
		if len(envelope.Errors) > 0 {
			e := envelope.Errors[0]
			detail = fmt.Sprintf(" (%d) %s", e.Code, e.Message)
			for _, secret := range []string{token, c.token} {
				if secret != "" {
					detail = strings.ReplaceAll(detail, secret, "[redacted]")
				}
			}
		}
		return status, fmt.Errorf("%s %s: %s%s", method, path, resp.Status, detail)
	}
	if result != nil {
		err = json.Unmarshal(envelope.Result, result)
	}
	return status, err
}

type Session struct {
	JWT     string
	Buckets [][]string
}

func (c *Client) Register(files assets.Manifest) (Session, error) {
	body, err := json.Marshal(map[string]assets.Manifest{"manifest": files})
	if err != nil {
		return Session{}, err
	}
	var s Session
	_, err = c.request("POST", c.script+"/assets-upload-session", c.token, "application/json", body, &s)
	if err == nil && (s.JWT == "" || s.Buckets == nil) {
		err = errors.New("invalid upload session")
	}
	return s, err
}
