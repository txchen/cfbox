package cloudflare

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func configDir() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return dir, nil
	}
	if runtime.GOOS == "windows" {
		if dir := os.Getenv("APPDATA"); dir != "" {
			return filepath.Join(dir, "xdg.config"), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Preferences"), nil
	case "windows":
		return filepath.Join(home, "AppData", "Roaming", "xdg.config"), nil
	default:
		return filepath.Join(home, ".config"), nil
	}
}

func ValidateProfile(name string) error {
	if name == "default" {
		return nil
	}
	if !identifier.MatchString(name) || strings.EqualFold(name, "default") || strings.EqualFold(name, "staging") {
		return fmt.Errorf("invalid or reserved cf profile name %q", name)
	}
	return nil
}

func boundProfile(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "profiles", "directory-bindings.json"))
	if os.IsNotExist(err) {
		return "default", nil
	}
	if err != nil {
		return "", err
	}
	var bindings map[string]string
	if err := json.Unmarshal(data, &bindings); err != nil {
		return "", fmt.Errorf("cf directory bindings: %w", err)
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	// cf matches the physical working directory, while Getwd can preserve a symlink in PWD.
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	for {
		if name, ok := bindings[dir]; ok {
			return name, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "default", nil
		}
		dir = parent
	}
}

func credentials(profile string) (string, error) {
	if token := os.Getenv("CLOUDFLARE_API_TOKEN"); token != "" {
		return token, nil
	}
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(dir, "cloudflare")
	if profile == "" {
		profile, err = boundProfile(root)
		if err != nil {
			return "", err
		}
	}
	if err := ValidateProfile(profile); err != nil {
		return "", err
	}
	login := "cf auth login"
	if profile != "default" {
		login = "cf auth create " + profile
	}
	invalid := fmt.Errorf("missing, invalid or expired credentials for cf profile %q: run %s or set CLOUDFLARE_API_TOKEN", profile, login)
	store, err := os.OpenRoot(filepath.Join(root, "config"))
	if err != nil {
		return "", invalid
	}
	defer store.Close()
	f, err := store.Open(profile + ".json")
	if err != nil {
		if _, statErr := store.Stat(profile + ".enc"); statErr == nil {
			hint := "cf auth login --no-use-keyring"
			if profile != "default" {
				hint += " followed by " + login
			}
			return "", fmt.Errorf("cf profile %q is keyring-encrypted: set CLOUDFLARE_API_TOKEN or run %s (disabling keyring removes encrypted credentials for all profiles)", profile, hint)
		}
		return "", invalid
	}
	defer f.Close()
	var config struct {
		Token  string    `json:"oauth_token"`
		Expiry time.Time `json:"expiration_time"`
	}
	if json.NewDecoder(f).Decode(&config) != nil || config.Token == "" || !config.Expiry.After(time.Now()) {
		return "", invalid
	}
	return config.Token, nil
}
