package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// credentialsFile is the name of the file ajs login writes in the config
// directory. It holds the API URL and token, mode 0600.
const credentialsFile = "credentials.json"

// credentials is what ajs login stores.
type credentials struct {
	APIURL string `json:"api_url"`
	Token  string `json:"token"`
}

// defaultConfigDir is $AJS_CONFIG_DIR, else <user config dir>/ajs.
func defaultConfigDir(getenv func(string) string) (string, error) {
	if d := getenv("AJS_CONFIG_DIR"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find config directory: %w", err)
	}
	return filepath.Join(base, "ajs"), nil
}

func credentialsPath(env Env) (string, error) {
	dir, err := env.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, credentialsFile), nil
}

// loadCredentials reads the stored login, or returns nil when there is
// none. It refuses a file that others can read or write.
func loadCredentials(env Env) (*credentials, error) {
	path, err := credentialsPath(env)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read credentials: %w", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, &cliError{
			code:    "permission_denied",
			message: fmt.Sprintf("credentials file %s has mode %#o; it must be 0600: run chmod 600 on it or ajs login again", path, info.Mode().Perm()),
			exit:    exitAuth,
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read credentials: %w", err)
	}
	var c credentials
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("read credentials %s: invalid JSON", path)
	}
	return &c, nil
}

// saveCredentials writes c atomically: a 0600 temporary file in a 0700
// directory, renamed over the old file.
func saveCredentials(env Env, c credentials) (string, error) {
	path, err := credentialsPath(env)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create config directory: %w", err)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode credentials: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".credentials-*")
	if err != nil {
		return "", fmt.Errorf("write credentials: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write credentials: %w", err)
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write credentials: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write credentials: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("write credentials: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("write credentials: %w", err)
	}
	return path, nil
}

// removeCredentials deletes the stored login; it reports whether there was
// one.
func removeCredentials(env Env) (bool, error) {
	path, err := credentialsPath(env)
	if err != nil {
		return false, err
	}
	err = os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("remove credentials: %w", err)
	}
	return true, nil
}
