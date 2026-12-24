package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"sort"
	"strings"

	"github.com/txchen/cfbox/internal/assets"
	"github.com/txchen/cfbox/internal/cloudflare"
)

func main() {
	if err := run(os.Args[1:], cloudflare.API); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "cfbox:", err)
		os.Exit(1)
	}
}

func run(args []string, base string) error {
	const usage = "usage: cfbox {sync|check|apply|remove} [--config FILE] [--worker NAME] [--ledger DIR] [options]"
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd := args[0]
	switch cmd {
	case "-h", "--help":
		fmt.Println(usage)
		return nil
	case "sync", "check", "apply", "remove":
	default:
		return errors.New(usage)
	}
	var o options
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	file := fs.String("config", "cfbox.json", "project configuration file")
	fs.StringVar(&o.profile, "profile", "", "Cloudflare CLI auth profile")
	fs.StringVar(&o.worker, "worker", "", "Worker name")
	fs.StringVar(&o.dir, "ledger", "", "ledger directory")
	fs.StringVar(&o.account, "account-id", "", "Cloudflare account")
	if cmd == "sync" || cmd == "remove" {
		fs.StringVar(&o.prefix, "prefix", "", "asset URL prefix")
	}
	if cmd == "sync" {
		fs.StringVar(&o.local, "dir", "", "local asset directory")
		fs.BoolVar(&o.dry, "dry-run", false, "only compute local diff")
		fs.BoolVar(&o.overlay, "overlay", false, "add or update files without deleting unmentioned paths")
	}
	if cmd != "check" {
		fs.StringVar(&o.scriptPath, "script", "", "ES module with ASSETS binding")
		fs.StringVar(&o.date, "compatibility-date", "2025-04-01", "Worker compatibility date")
		fs.StringVar(&o.config.HTML, "html-handling", "", "HTML routing mode")
		fs.StringVar(&o.config.NotFound, "not-found-handling", "", "missing asset behavior")
		fs.BoolVar(&o.config.First, "run-worker-first", false, "invoke script before assets")
		fs.BoolVar(&o.disable, "no-workers-dev", false, "disable workers.dev and preview URLs")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(usage)
	}
	if err := o.loadConfig(*file, fs, cmd == "check"); err != nil {
		return err
	}
	if o.worker == "" || o.dir == "" {
		return errors.New("worker and ledger are required via flags or configuration")
	}
	if o.config.First && o.scriptPath == "" {
		return errors.New("--run-worker-first requires --script")
	}
	return o.execute(cmd, base)
}

type options struct {
	worker, dir, account, profile   string
	prefix, local, scriptPath, date string
	dry, overlay, disable           bool
	config                          cloudflare.Config
}

func (o options) execute(cmd, base string) error {
	ledger, err := assets.Load(o.dir)
	if err != nil {
		if cmd != "sync" || !os.IsNotExist(err) {
			return err
		}
		ledger = assets.Ledger{}
	}
	var sources assets.Sources
	var save func() error
	var entry assets.Entry
	if cmd == "sync" || cmd == "remove" {
		prefix, err := assets.Normalize(o.prefix)
		if err != nil {
			return err
		}
		old, exists := ledger[prefix]
		var files assets.Manifest
		if cmd == "remove" {
			if !exists {
				return fmt.Errorf("unknown prefix %s", prefix)
			}
			delete(ledger, prefix)
			save = old.Remove
		} else {
			if o.local == "" {
				return errors.New("--dir is required")
			}
			if o.overlay && !exists {
				return fmt.Errorf("unknown prefix %s", prefix)
			}
			files, sources, err = assets.Scan(o.local, prefix)
			if err != nil {
				return err
			}
			if o.overlay {
				merged := maps.Clone(old.Files)
				maps.Copy(merged, files)
				files = merged
			}
			if err = ledger.Replace(o.dir, prefix, files); err != nil {
				return err
			}
			entry = ledger[prefix]
		}
		diff(prefix, old.Files, files)
	}
	manifest, err := ledger.Merge()
	if err != nil {
		return err
	}
	if o.dry {
		return nil
	}
	var script []byte
	if o.scriptPath != "" {
		script, err = os.ReadFile(o.scriptPath)
		if err != nil {
			return err
		}
	}
	client, err := cloudflare.New(base, o.account, o.worker, o.profile)
	if err != nil {
		return err
	}
	session, err := client.Register(manifest)
	if err != nil {
		return err
	}
	fmt.Printf("buckets=%d\n", len(session.Buckets))
	if err = preflight(session.Buckets, ledger, sources); err != nil {
		return err
	}
	if cmd == "check" {
		return nil
	}
	jwt, err := client.Upload(session, sources)
	if err != nil {
		return err
	}
	if cmd == "sync" {
		staged, err := entry.Stage()
		if err != nil {
			return err
		}
		defer os.Remove(staged)
		save = func() error { return entry.Commit(staged) }
	}
	if err = client.Deploy(jwt, o.date, o.config, script); err != nil {
		return err
	}
	// Routing is a separate API call. Record the live manifest even if routing fails.
	var saveErr, routeErr error
	if save != nil {
		if err = save(); err != nil {
			saveErr = fmt.Errorf("deployed but ledger update failed: %w", err)
		}
	}
	if o.disable {
		if err = client.DisableSubdomain(); err != nil {
			routeErr = fmt.Errorf("deployed but disabling workers.dev failed: %w", err)
		}
	}
	return errors.Join(saveErr, routeErr)
}

func diff(prefix string, old, next assets.Manifest) {
	var added, changed int
	for key, file := range next {
		if prev, ok := old[key]; !ok {
			added++
		} else if prev != file {
			changed++
		}
	}
	fmt.Printf("%s +%d / ~%d / -%d\n", prefix, added, changed, len(old)+added-len(next))
}

func preflight(buckets [][]string, ledger assets.Ledger, sources assets.Sources) error {
	missing := map[string]bool{}
	for i, b := range buckets {
		if len(b) == 0 {
			return errors.New("unexpected empty upload bucket")
		}
		fmt.Printf("bucket %d: %s\n", i+1, strings.Join(b, " "))
		for _, hash := range b {
			if sources[hash] == "" {
				missing[hash] = true
			}
		}
	}
	if len(missing) == 0 {
		return nil
	}
	var lines []string
	for prefix, entry := range ledger {
		for key, file := range entry.Files {
			if _, ok := missing[file.Hash]; ok {
				lines = append(lines, fmt.Sprintf("%s %s (%s)", prefix, key, file.Hash))
				missing[file.Hash] = false
			}
		}
	}
	for hash, unknown := range missing {
		if unknown {
			lines = append(lines, "unknown hash "+hash)
		}
	}
	sort.Strings(lines)
	return fmt.Errorf("Cloudflare needs unavailable assets:\n%s", strings.Join(lines, "\n"))
}
