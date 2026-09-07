package report

import (
	"path/filepath"
	"strings"
	"testing"
)

const reset = "\x1b[0m"

func TestRenderBanner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, "Projects", "acme")

	tests := []struct {
		name string
		b    Banner
		want string
	}{
		{
			"whole project",
			Banner{Version: "1.2.3", IDE: "PhpStorm 2026.2.1", Project: root, Config: "ij-inspect.yml"},
			"\n  IJ Inspect:  1.2.3\n         IDE:  PhpStorm 2026.2.1\n" +
				"     Project:  ~/Projects/acme\n" +
				"      Config:  ij-inspect.yml\n",
		},
		{
			"one file",
			Banner{Version: "1.2.3", IDE: "PhpStorm 2026.2.1", Project: root, Scope: "app/x.install", Config: "ij-inspect.yml"},
			"\n  IJ Inspect:  1.2.3\n         IDE:  PhpStorm 2026.2.1\n" +
				"     Project:  ~/Projects/acme\n" +
				"       Scope:  app/x.install\n" +
				"      Config:  ij-inspect.yml\n",
		},
		{
			// No IDE was started and no config file was found: the banner has
			// to say both.
			"cached, on the defaults",
			Banner{Version: "1.2.3", Project: root, Config: "built-in defaults, no ij-inspect.yml"},
			"\n  IJ Inspect:  1.2.3\n         IDE:  skipped (--cache)\n" +
				"     Project:  ~/Projects/acme\n" +
				"      Config:  built-in defaults, no ij-inspect.yml\n",
		},
		{
			"outside home",
			Banner{Version: "1.2.3", IDE: "GoLand 2026.1", Project: "/srv/app", Config: "/etc/ij-inspect.yml"},
			"\n  IJ Inspect:  1.2.3\n         IDE:  GoLand 2026.1\n" +
				"     Project:  /srv/app\n" +
				"      Config:  /etc/ij-inspect.yml\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b strings.Builder
			RenderBanner(&b, tt.b, Options{})
			if b.String() != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", b.String(), tt.want)
			}
		})
	}
}

// Keys are blue and their colons white; values carry no color of their own,
// except Config, which is bright white.
func TestRenderBannerColor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	var b strings.Builder
	RenderBanner(&b, Banner{
		Version: "1.2.3",
		IDE:     "PhpStorm 2026.2.1",
		Project: filepath.Join(home, "acme"),
		Scope:   "app/x.install",
		Config:  "built-in defaults, no ij-inspect.yml",
	}, Options{Color: true})

	blue, white, dim, bold := "\x1b[94m", "\x1b[97m", "\x1b[2m", "\x1b[1m"
	want := "\n  " + bold + blue + "IJ Inspect" + reset + white + ":" + reset + "  " + dim + "1.2.3" + reset + "\n" +
		"  " + blue + "       IDE" + reset + white + ":" + reset + "  PhpStorm 2026.2.1\n" +
		"  " + blue + "   Project" + reset + white + ":" + reset + "  ~/acme\n" +
		"  " + blue + "     Scope" + reset + white + ":" + reset + "  app/x.install\n" +
		"  " + blue + "    Config" + reset + white + ":" + reset + "  " + white + "built-in defaults, no ij-inspect.yml" + reset + "\n"
	if b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

// -v rows share the banner's key column, and their paths are shortened too.
func TestDetail(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	var b strings.Builder
	Detail(&b, Options{}, "Results", filepath.Join(home, ".cache", "ij-inspect", "results", "acme"))
	if want := "     Results:  ~/.cache/ij-inspect/results/acme\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}

	b.Reset()
	Detail(&b, Options{Color: true}, "Sandbox", "/tmp/sb")
	if want := "  \x1b[94m   Sandbox\x1b[0m\x1b[97m:\x1b[0m  \x1b[2m/tmp/sb\x1b[0m\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

// A rule needs a width to draw to, so off a terminal it is just the blank line
// it would otherwise sit inside.
func TestRule(t *testing.T) {
	for name, tc := range map[string]struct {
		o    Options
		want string
	}{
		"piped":    {Options{}, "\n"},
		"terminal": {Options{Width: 8}, "\n────────\n\n"},
		"colored":  {Options{Width: 8, Color: true}, "\n\x1b[90m────────\x1b[0m\n\n"},
	} {
		t.Run(name, func(t *testing.T) {
			ambiguousWidth(t, false)
			var b strings.Builder
			Rule(&b, tc.o)
			if b.String() != tc.want {
				t.Errorf("got %q, want %q", b.String(), tc.want)
			}
		})
	}
}

// The rule is drawn in columns, not in runes: a CJK locale renders U+2500 two
// columns wide, so it takes half as many of them to reach the margin — and an
// odd width buys no half glyph, it leaves the last column blank.
func TestRuleEastAsian(t *testing.T) {
	ambiguousWidth(t, true)
	var b strings.Builder
	Rule(&b, Options{Width: 9})
	if want := "\n────\n\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

// An unset version must not leave the key trailing two spaces.
func TestRenderBannerWithoutVersion(t *testing.T) {
	var b strings.Builder
	RenderBanner(&b, Banner{Project: "/srv/app", Config: "ij-inspect.yml"}, Options{})
	if want := "\n  IJ Inspect:\n"; !strings.HasPrefix(b.String(), want) {
		t.Errorf("got %q, want it to start with %q", b.String(), want)
	}
}

// A sibling directory whose name merely starts with $HOME is not under it.
func TestTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for in, want := range map[string]string{
		home:               "~",
		home + "/a/b":      "~/a/b",
		home + "sibling/a": home + "sibling/a",
		"/srv/app":         "/srv/app",
		"relative/path":    "relative/path",
	} {
		if got := tilde(in); got != want {
			t.Errorf("tilde(%q) = %q, want %q", in, got, want)
		}
	}
}
