package report

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mattn/go-runewidth"
)

// tool is the banner's first key: the run names itself before it names what it
// ran on. Spelled for reading rather than for typing — the banner is prose,
// not a command line. The report package is this binary's own, so it may as
// well know the name rather than have every call site pass the same string.
const tool = "IJ Inspect"

// keyWidth right-aligns the keys into one column, so the colons that follow
// them and the values after that each line up too. The tool's own name is the
// longest key there is, so it sets the column.
const keyWidth = len(tool)

// Banner is the header a run prints to stderr before the report: which IDE,
// which project, which part of it, and what decided the filtering. The paths
// nobody reads unless something is wrong — the IDE install, the sandbox, the
// results cache — are Details that only -v adds.
type Banner struct {
	Version string // this tool's version, dimmed beside its name
	IDE     string // "PhpStorm 2026.2.1"; empty when --cache skips the IDE
	Project string // absolute path of the project root
	Scope   string // root-relative path analyzed, empty for the whole project
	Config  string // where the filtering rules came from
}

// RenderBanner writes the banner rows: blue keys, white colons, plain values.
// It opens with a blank line, so the block stands clear of the shell prompt
// that invoked it. The tool is the first key rather than a title above the
// block, so every line of the header shares one key column.
func RenderBanner(w io.Writer, b Banner, o Options) {
	p := colors(o)
	fmt.Fprintln(w)
	row(w, p, p.bold+p.blue, tool, p.dim, b.Version)
	if b.IDE != "" {
		row(w, p, p.blue, "IDE", "", b.IDE)
	} else {
		row(w, p, p.blue, "IDE", p.dim, "skipped (--cache)")
	}
	row(w, p, p.blue, "Project", "", tilde(b.Project))
	if b.Scope != "" {
		row(w, p, p.blue, "Scope", "", b.Scope)
	}
	row(w, p, p.blue, "Config", p.white, b.Config)
}

// Detail writes one more banner row in the same column, its value dimmed: the
// paths -v adds matter when something is wrong and are noise when it is not.
func Detail(w io.Writer, o Options, key, path string) {
	p := colors(o)
	row(w, p, p.blue, key, p.dim, tilde(path))
}

// dash is the glyph a seam is drawn with. U+2500 is East-Asian Ambiguous, so
// what it costs is a property of the reader's locale rather than of the rune,
// which is why Rule has to ask instead of assuming.
const dash = '─'

// Rule writes a horizontal rule with a blank line on either side: the seam
// between two blocks of output. Off a terminal there is no width to draw to,
// so it degrades to the blank line alone rather than guessing one. Gray, since
// a seam that competes with the blocks it separates has stopped being a seam.
func Rule(w io.Writer, o Options) {
	fmt.Fprintln(w)
	if o.Width <= 0 {
		return
	}
	p := colors(o)
	// The rule is counted in columns like every other row, not one rune per
	// column: under a CJK locale a dash is two columns wide, and a rune per
	// column would draw twice the terminal and wrap onto a second line — a seam
	// that is itself two lines. An odd width leaves the last column blank,
	// which is the one thing a seam can spare. The floor of one keeps the
	// repeat count out of a division by zero: no width table gives a printable
	// rune zero columns, but a rule is not worth a panic.
	cells := max(runewidth.RuneWidth(dash), 1)
	fmt.Fprintln(w, p.paint(p.gray, strings.Repeat(string(dash), o.Width/cells)))
	fmt.Fprintln(w)
}

// row writes one right-aligned "key:  value" line. keyCode styles the key and
// code the value; the colon between them is always white.
func row(w io.Writer, p palette, keyCode, key, code, value string) {
	line(w, fmt.Sprintf("  %s%s  %s",
		p.paint(keyCode, fmt.Sprintf("%*s", keyWidth, key)),
		p.paint(p.white, ":"),
		p.paint(code, value)))
}

// tilde shortens a path under the home directory the way a shell prompt does.
// The banner is orientation, and $HOME spelled out on every row is noise.
func tilde(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || !strings.HasPrefix(path, home) {
		return path
	}
	rest := path[len(home):]
	if rest == "" {
		return "~"
	}
	if rest[0] != filepath.Separator {
		return path // /home/username is not under /home/user
	}
	return "~" + rest
}
