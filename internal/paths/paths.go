package paths

import (
	"os"
	"path/filepath"
	"strings"
)

// ConfigDir returns $XDG_CONFIG_HOME/coyote when XDG_CONFIG_HOME is set,
// otherwise ~/.config/coyote.
func ConfigDir() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "coyote")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".config", "coyote")
	}
	return filepath.Join(home, ".config", "coyote")
}

func SocketPath() string    { return filepath.Join(ConfigDir(), "coyote.sock") }
func PidPath() string       { return filepath.Join(ConfigDir(), "daemon.pid") }
func DaemonLogPath() string { return filepath.Join(ConfigDir(), "daemon.log") }
func DaemonDBPath() string  { return filepath.Join(ConfigDir(), "daemon.db") }
func TokenPath() string     { return filepath.Join(ConfigDir(), "api.token") }
func TasksDir() string      { return filepath.Join(ConfigDir(), "tasks") }

func TaskDir(id string) string     { return filepath.Join(TasksDir(), id) }
func TaskLogPath(id string) string { return filepath.Join(TaskDir(id), "task.log") }

// EnsureDir creates dir with 0700 (and parents) if missing.
func EnsureDir(dir string) error {
	return os.MkdirAll(dir, 0o700)
}

// EnsureConfigDir creates the base config dir and tasks dir.
func EnsureConfigDir() error {
	if err := EnsureDir(ConfigDir()); err != nil {
		return err
	}
	return EnsureDir(TasksDir())
}

// WriteToken stores the API bearer token with mode 0600, replacing any
// previous one. The file is created with the final mode (never world-readable
// even briefly) and swapped into place atomically.
func WriteToken(token string) error {
	if err := EnsureConfigDir(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(ConfigDir(), "api.token.*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(token + "\n"); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), TokenPath())
}

// ReadToken returns the stored bearer token.
func ReadToken() (string, error) {
	b, err := os.ReadFile(TokenPath())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}
