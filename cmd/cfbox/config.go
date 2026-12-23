package main

import (
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/txchen/cfbox/internal/cloudflare"
)

type projectConfig struct {
	Worker   string  `json:"worker"`
	Ledger   string  `json:"ledger"`
	Account  string  `json:"accountId"`
	Profile  *string `json:"profile"`
	Script   string  `json:"script"`
	Date     string  `json:"compatibilityDate"`
	HTML     string  `json:"htmlHandling"`
	NotFound string  `json:"notFoundHandling"`
	First    bool    `json:"runWorkerFirst"`
	Disable  bool    `json:"noWorkersDev"`
}

func readConfig(path string, required bool) (*projectConfig, error) {
	var cfg *projectConfig
	f, err := os.Open(path)
	if !required && os.IsNotExist(err) {
		return &projectConfig{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if cfg == nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return nil, fmt.Errorf("%s: expected one JSON object", path)
	}
	for _, p := range []*string{&cfg.Ledger, &cfg.Script} {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(filepath.Dir(path), *p)
		}
	}
	return cfg, nil
}

func (o *options) loadConfig(path string, fs *flag.FlagSet, check bool) error {
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	cfg, err := readConfig(path, set["config"])
	if err != nil {
		return err
	}
	if !set["worker"] {
		o.worker = cfg.Worker
	}
	if !set["ledger"] {
		o.dir = cfg.Ledger
	}
	if !set["account-id"] {
		o.account = cmp.Or(os.Getenv("CLOUDFLARE_ACCOUNT_ID"), cfg.Account)
	}
	profile := cfg.Profile
	if env := os.Getenv("CLOUDFLARE_AUTH_PROFILE"); env != "" {
		profile = &env
	}
	if set["profile"] {
		profile = &o.profile
	}
	if profile != nil {
		if err := cloudflare.ValidateProfile(*profile); err != nil {
			return err
		}
		o.profile = *profile
	}
	if check {
		return nil
	}
	if !set["script"] {
		o.scriptPath = cfg.Script
	}
	if !set["compatibility-date"] && cfg.Date != "" {
		o.date = cfg.Date
	}
	if !set["html-handling"] {
		o.config.HTML = cfg.HTML
	}
	if !set["not-found-handling"] {
		o.config.NotFound = cfg.NotFound
	}
	if !set["run-worker-first"] {
		o.config.First = cfg.First
	}
	if !set["no-workers-dev"] {
		o.disable = cfg.Disable
	}
	return nil
}
