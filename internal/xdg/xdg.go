// Package xdg is the one place XDG_DATA_HOME is read, so discovery and the
// sandbox cannot disagree about where JetBrains data lives.
package xdg

import (
	"os"
	"path/filepath"
)

// DataHome returns $XDG_DATA_HOME, or ~/.local/share when it is unset or —
// as the spec requires of any value that is not absolute — ignored.
func DataHome() (string, error) {
	if d := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share"), nil
}
