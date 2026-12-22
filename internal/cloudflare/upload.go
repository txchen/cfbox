package cloudflare

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/textproto"
	"sync"
	"time"

	"github.com/txchen/cfbox/internal/assets"
)

func part(w *multipart.Writer, name, typ string) (io.Writer, error) {
	return w.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {fmt.Sprintf(`form-data; name="%s"; filename="%s"`, name, name)},
		"Content-Type":        {typ},
	})
}

func (c *Client) bucket(jwt string, hashes []string, sources assets.Sources) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for _, hash := range hashes {
		name := sources[hash]
		dst, err := part(w, hash, assets.ContentType(name))
		if err != nil {
			return "", err
		}
		file, err := assets.Encode(name, dst)
		if err != nil {
			return "", err
		}
		if file.Hash != hash {
			return "", fmt.Errorf("%s changed since scan", name)
		}
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	for attempt := 0; ; attempt++ {
		var result struct{ JWT string }
		status, err := c.request("POST", "/assets/upload?base64=true", jwt, w.FormDataContentType(), body.Bytes(), &result)
		if err == nil || attempt >= 3 || (status != 429 && status < 500) {
			return result.JWT, err
		}
		time.Sleep((250 * time.Millisecond) << attempt)
	}
}

func (c *Client) Upload(s Session, sources assets.Sources) (string, error) {
	if len(s.Buckets) == 0 {
		return s.JWT, nil
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var completion string
	var failure error
	for range min(3, len(s.Buckets)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if failure != nil || len(s.Buckets) == 0 {
					mu.Unlock()
					return
				}
				bucket := s.Buckets[0]
				s.Buckets = s.Buckets[1:]
				mu.Unlock()
				jwt, err := c.bucket(s.JWT, bucket, sources)
				mu.Lock()
				if err != nil {
					failure = err
				}
				if jwt != "" {
					completion = jwt
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if failure != nil {
		return "", failure
	}
	if completion == "" {
		return "", errors.New("no completion JWT after upload")
	}
	return completion, nil
}

type Config struct {
	HTML     string `json:"html_handling,omitempty"`
	NotFound string `json:"not_found_handling,omitempty"`
	First    bool   `json:"run_worker_first,omitempty"`
}

func (c *Client) Deploy(jwt, date string, config Config, script []byte) error {
	metadata := map[string]any{
		"assets":             map[string]any{"jwt": jwt, "config": config},
		"compatibility_date": date,
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if script != nil {
		metadata["main_module"] = "worker.mjs"
		metadata["bindings"] = []map[string]string{{"type": "assets", "name": "ASSETS"}}
		dst, err := part(w, "worker.mjs", "application/javascript+module")
		if err != nil {
			return err
		}
		if _, err = dst.Write(script); err != nil {
			return err
		}
	}
	dst, err := w.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="metadata"`}, "Content-Type": {"application/json"}})
	if err != nil {
		return err
	}
	if err = json.NewEncoder(dst).Encode(metadata); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	_, err = c.request("PUT", c.script, c.token, w.FormDataContentType(), body.Bytes(), nil)
	return err
}

func (c *Client) DisableSubdomain() error {
	_, err := c.request("POST", c.script+"/subdomain", c.token, "application/json", []byte(`{"enabled":false,"previews_enabled":false}`), nil)
	return err
}
