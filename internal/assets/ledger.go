package assets

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type Entry struct {
	Version   int       `json:"version"`
	Prefix    string    `json:"prefix"`
	UpdatedAt time.Time `json:"updatedAt"`
	Files     Manifest  `json:"files"`
	filename  string
}

type Ledger map[string]Entry

func validPath(s string) bool {
	return utf8.ValidString(s) && path.Clean(s) == s && !strings.ContainsAny(s, "\\\x00\r\n")
}

func Normalize(s string) (string, error) {
	if s == "" {
		return "", fmt.Errorf("prefix is required")
	}
	p := "/" + strings.Trim(s, "/")
	if !validPath(p) {
		return "", fmt.Errorf("invalid prefix %q", s)
	}
	if p == "/" {
		return p, nil
	}
	return p + "/", nil
}

func Load(dir string) (Ledger, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	l := Ledger{}
	for _, d := range entries {
		if !strings.HasSuffix(d.Name(), ".json") {
			continue
		}
		if !d.Type().IsRegular() {
			return nil, fmt.Errorf("expected regular ledger file: %s", d.Name())
		}
		name := filepath.Join(dir, d.Name())
		data, err := os.ReadFile(name)
		if err != nil {
			return nil, fmt.Errorf("read ledger: %w", err)
		}
		var e Entry
		if err = json.Unmarshal(data, &e); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if _, exists := l[e.Prefix]; exists {
			return nil, fmt.Errorf("duplicate prefix %q", e.Prefix)
		}
		e.filename = name
		l[e.Prefix] = e
	}
	if _, err := l.Merge(); err != nil {
		return nil, err
	}
	return l, nil
}

var digest = regexp.MustCompile("^[0-9a-f]{32}$")

func (l Ledger) Merge() (Manifest, error) {
	all := Manifest{}
	var prefixes []string
	for p, e := range l {
		normalized, err := Normalize(p)
		if err != nil || normalized != p || p != e.Prefix || e.Version != 1 || e.Files == nil || e.UpdatedAt.IsZero() {
			return nil, fmt.Errorf("invalid ledger entry for %q", p)
		}
		prefixes = append(prefixes, p)
		for key, f := range e.Files {
			if !strings.HasPrefix(key, p) || !validPath(key) || key == p {
				return nil, fmt.Errorf("invalid asset path %q for prefix %q", key, p)
			}
			if !digest.MatchString(f.Hash) || f.Size < 0 || f.Size > MaxSize {
				return nil, fmt.Errorf("invalid hash or size for %q", key)
			}
		}
		maps.Copy(all, e.Files)
	}
	sort.Strings(prefixes)
	for i := 1; i < len(prefixes); i++ {
		if strings.HasPrefix(prefixes[i], prefixes[i-1]) {
			return nil, fmt.Errorf("overlapping prefixes %s and %s", prefixes[i-1], prefixes[i])
		}
	}
	return all, nil
}

func (l Ledger) Replace(dir, p string, files Manifest) error {
	name := l[p].filename
	if name == "" {
		stem := strings.Trim(p, "/")
		if stem == "" {
			stem = "/"
		}
		name = filepath.Join(dir, url.PathEscape(stem)+".json")
		if _, err := os.Lstat(name); err == nil {
			return fmt.Errorf("ledger filename already in use: %s", name)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	l[p] = Entry{1, p, time.Now().UTC(), files, name}
	return nil
}

func (e Entry) Remove() error { return os.Remove(e.filename) }

// Stage checks that the new entry can be written before deploying. Only
// the final rename makes it visible to Load.
func (e Entry) Stage() (string, error) {
	data, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(e.filename)
	if err = os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".cfbox-*")
	if err != nil {
		return "", err
	}

	_, err = f.Write(append(data, '\n'))
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func (e Entry) Commit(staged string) error {
	return os.Rename(staged, e.filename)
}
