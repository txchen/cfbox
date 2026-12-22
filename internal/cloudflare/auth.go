package cloudflare

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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

func credentials() (string, error) {
	if token := os.Getenv("CLOUDFLARE_API_TOKEN"); token != "" {
		return token, nil
	}
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(dir, "cloudflare", "config", "default.json"))
	var config struct {
		Token  string    `json:"oauth_token"`
		Expiry time.Time `json:"expiration_time"`
	}
	if err != nil || json.Unmarshal(data, &config) != nil || config.Token == "" || !config.Expiry.After(time.Now()) {
		return "", errors.New("missing, invalid or expired credentials: run cf auth login or set CLOUDFLARE_API_TOKEN")
	}
	return config.Token, nil
}
