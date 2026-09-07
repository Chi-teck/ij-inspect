package xdg

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDataHome(t *testing.T) {
	tests := []struct {
		name string
		set  bool // whether XDG_DATA_HOME is present at all
		xdg  string
		want string // "" means $HOME/.local/share
	}{
		{name: "unset", set: false},
		{name: "empty", set: true, xdg: ""},
		{name: "absolute", set: true, xdg: "/data", want: "/data"},
		// The spec says a relative value must be ignored, not honored.
		{name: "relative", set: true, xdg: "relative/data"},
		// A leading ~ is not expanded by the shell in an exported value, so it
		// is not absolute either.
		{name: "tilde", set: true, xdg: "~/data"},
	}
	home := t.TempDir()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", home)
			// t.Setenv first either way: it is what registers the restore.
			t.Setenv("XDG_DATA_HOME", tt.xdg)
			if !tt.set {
				_ = os.Unsetenv("XDG_DATA_HOME")
			}
			want := tt.want
			if want == "" {
				want = filepath.Join(home, ".local", "share")
			}
			got, err := DataHome()
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("DataHome() = %q, want %q", got, want)
			}
		})
	}
}

// Without HOME the fallback has no base: an error beats a cwd-relative path.
func TestDataHomeNoHome(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "")
	if got, err := DataHome(); err == nil {
		t.Errorf("DataHome() = %q, nil; want an error with HOME unset", got)
	}
}
