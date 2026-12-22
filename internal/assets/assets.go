package assets

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"lukechampine.com/blake3"
)

const MaxSize = 25 << 20

type File struct {
	Hash string `json:"hash"`
	Size int64  `json:"size"`
}
type Manifest map[string]File
type Sources map[string]string // hash to local filename

// Encode streams the same base64 bytes into the multipart body and the digest.
func Encode(name string, dst io.Writer) (File, error) {
	f, err := os.Open(name)
	if err != nil {
		return File{}, err
	}
	defer f.Close()
	h := blake3.New(16, nil)
	enc := base64.NewEncoder(base64.StdEncoding, io.MultiWriter(h, dst))
	n, err := io.Copy(enc, io.LimitReader(f, MaxSize+1))
	if err != nil {
		return File{}, err
	}
	if n > MaxSize {
		return File{}, fmt.Errorf("%s exceeds 25 MiB", name)
	}
	if err := enc.Close(); err != nil {
		return File{}, err
	}
	io.WriteString(h, strings.TrimPrefix(extension(name), "."))
	return File{hex.EncodeToString(h.Sum(nil)), n}, nil
}

func Scan(dir, prefix string) (Manifest, Sources, error) {
	files := Manifest{}
	sources := Sources{}
	dir = filepath.Clean(dir)
	err := filepath.WalkDir(dir, func(name string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if name == dir || !d.Type().IsRegular() {
			return fmt.Errorf("expected a directory containing only regular files: %s", name)
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		file, err := Encode(name, io.Discard)
		if err != nil {
			return err
		}
		files[prefix+filepath.ToSlash(rel)] = file
		sources[file.Hash] = name
		return nil
	})
	return files, sources, err
}

var types = map[string]string{
	".html": "text/html", ".htm": "text/html",
	".js": "text/javascript", ".mjs": "text/javascript",
	".css": "text/css", ".json": "application/json",
	".wasm": "application/wasm", ".svg": "image/svg+xml", ".png": "image/png", ".webp": "image/webp",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".ico": "image/x-icon", ".gif": "image/gif",
	".woff2": "font/woff2", ".ttf": "font/ttf", ".mp3": "audio/mpeg", ".m4a": "audio/mp4",
	".ogg": "audio/ogg", ".wav": "audio/wav", ".br": "application/octet-stream", ".gz": "application/gzip",
	".txt": "text/plain", ".xml": "application/xml", ".mp4": "video/mp4", ".webmanifest": "application/manifest+json",
}

// A lone leading dot does not give a file an extension. Hashing and
// multipart metadata must agree because Cloudflare deduplicates by hash.
func extension(name string) string {
	ext := filepath.Ext(name)
	if ext == filepath.Base(name) {
		return ""
	}
	return ext
}

func ContentType(name string) string {
	t := types[strings.ToLower(extension(name))]
	if t == "" {
		return "application/octet-stream"
	}
	if strings.HasPrefix(t, "text/") {
		return t + "; charset=utf-8"
	}
	return t
}
