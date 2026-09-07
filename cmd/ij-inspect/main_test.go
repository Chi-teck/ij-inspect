package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Chi-teck/ij-inspect/internal/config"
	"github.com/Chi-teck/ij-inspect/internal/ide"
	"github.com/Chi-teck/ij-inspect/internal/report"
	"github.com/Chi-teck/ij-inspect/internal/run"
)

// tempDir is t.TempDir() with its symlinks resolved. Any path the CLI prints
// has been through ide.FindRoot, which canonicalizes; a raw temp path would
// never match it on macOS (/var → /private/var) or under a symlinked TMPDIR.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// resultsDir is the whole-project slot the CLI will use for root. Derived the
// way the CLI derives it — the slot carries a digest of the canonical root, so
// a hand-built path would only ever match by luck.
func resultsDir(t *testing.T, root string) string {
	t.Helper()
	canonical, _, err := ide.FindRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := run.ResultsDir(canonical, "")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRunExitCodes(t *testing.T) {
	// A temp dir has no .idea anywhere above it, so a run pointed there stops
	// before any IDE is touched.
	noProject := t.TempDir()
	tests := []struct {
		name string
		args []string
		want int
	}{
		{"help", []string{"--help"}, 0},
		{"short help", []string{"-h"}, 0},
		{"version", []string{"--version"}, 0},
		{"unknown flag", []string{"--nope"}, 2},
		{"two paths", []string{"a", "b"}, 2},
		{"missing path", []string{"/does/not/exist"}, 2},
		{"cache with ide", []string{"--cache", "-i", "/opt/x"}, 2},
		{"bad color", []string{"--color", "rainbow"}, 2},
		{"cache with refresh", []string{"--cache", "--refresh-settings"}, 2},
		{"no project root", []string{noProject}, 3},
		// pflag semantics: shorthands bundle, and flags need not precede the
		// path. Both were a usage error under the standard flag package.
		{"bundled verbose", []string{"-vv", noProject}, 3},
		{"flag after path", []string{noProject, "--cache"}, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if got := cli(tt.args, &out, &errOut); got != tt.want {
				t.Errorf("cli(%v) = %d, want %d (stderr: %s)", tt.args, got, tt.want, errOut.String())
			}
		})
	}
}

// The flag checks do not depend on the mode that follows them. --init used to
// write its template over the very contradiction a run exits 2 on, and
// --list-ides listed IDEs with a --color value nothing could parse; both now
// answer the way the same command line is answered anywhere else.
func TestFlagChecksPrecedeTheMode(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	tests := []struct {
		name string
		args []string
	}{
		{"init with cache and ide", []string{"--init", "--cache", "-i", "/opt/x"}},
		{"init with refresh", []string{"--init", "--refresh-settings"}},
		// The path used to be read, stat'ed and then thrown away: --config won
		// outright, so --init --config ci.yml proj wrote ./ci.yml and never said
		// that proj played no part in it.
		{"init with config and path", []string{"--init", "--config", "ci.yml", dir}},
		{"list-ides with bad color", []string{"--list-ides", "--color", "sometimes"}},
		{"list-ides with ide", []string{"--list-ides", "-i", "/opt/x"}},
		{"list-ides with path", []string{"--list-ides", dir}},
		{"list-ides with init", []string{"--list-ides", "--init"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if got := cli(tt.args, &out, &errOut); got != 2 {
				t.Errorf("cli(%v) = %d, want 2 (stderr: %s)", tt.args, got, errOut.String())
			}
			// A refusal is a refusal: no listing, no path to a written file.
			if out.Len() != 0 {
				t.Errorf("cli(%v) wrote to stdout: %s", tt.args, out.String())
			}
		})
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("a refused --init wrote %v anyway", entries)
	}
}

// --init writes into the project root when there is one, else the cwd, and
// never overwrites.
func TestInitFlag(t *testing.T) {
	root := tempDir(t)
	if err := os.Mkdir(filepath.Join(root, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)

	var out, errOut bytes.Buffer
	if got := cli([]string{"--init"}, &out, &errOut); got != 0 {
		t.Fatalf("--init = %d (stderr: %s)", got, errOut.String())
	}
	want := filepath.Join(root, "ij-inspect.yml")
	if strings.TrimSpace(out.String()) != want {
		t.Errorf("printed %q, want %q", out.String(), want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Error(err)
	}
	if got := cli([]string{"--init"}, &out, &errOut); got != 2 {
		t.Errorf("second --init = %d, want 2", got)
	}

	// A positional path runs the root discovery from there, not from the cwd.
	root2 := tempDir(t)
	if err := os.Mkdir(filepath.Join(root2, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub2 := filepath.Join(root2, "sub")
	if err := os.Mkdir(sub2, 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if got := cli([]string{"--init", sub2}, &out, &errOut); got != 0 {
		t.Fatalf("--init with path = %d (stderr: %s)", got, errOut.String())
	}
	if want := filepath.Join(root2, "ij-inspect.yml"); strings.TrimSpace(out.String()) != want {
		t.Errorf("printed %q, want %q", out.String(), want)
	}
}

// A broken config is a usage error, found before any IDE is looked for.
func TestConfigErrorExits2(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ij-inspect.yml"), []byte("severity: strict\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if got := cli([]string{root}, &out, &errOut); got != 2 {
		t.Errorf("bad config = %d, want 2 (stderr: %s)", got, errOut.String())
	}
}

// --cache re-renders the previous run's results without any IDE. The results
// dir is under the user cache, so XDG_CACHE_HOME points it at a temp dir.
func TestCache(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	var out, errOut bytes.Buffer
	if got := cli([]string{"--cache", root}, &out, &errOut); got != 3 {
		t.Fatalf("--cache without results = %d, want 3 (stderr: %s)", got, errOut.String())
	}
	want := resultsDir(t, root)
	if !strings.Contains(errOut.String(), want) {
		t.Errorf("stderr does not name the results dir %q: %s", want, errOut.String())
	}

	if err := os.MkdirAll(want, 0o755); err != nil {
		t.Fatal(err)
	}
	// Metadata alone is what a previous run over a clean scope leaves behind.
	if err := os.WriteFile(filepath.Join(want, ".descriptions.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Unmarked, the same files are all a run killed on its first inspection
	// leaves: nothing to render, and rendering it would report a crash as a
	// clean project.
	out.Reset()
	errOut.Reset()
	if got := cli([]string{"--cache", root}, &out, &errOut); got != 3 {
		t.Fatalf("--cache on an unfinished run = %d, want 3 (stderr: %s)", got, errOut.String())
	}
	if err := os.WriteFile(filepath.Join(want, run.Marker), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if got := cli([]string{"--cache", root}, &out, &errOut); got != 0 {
		t.Fatalf("--cache with only .descriptions.json = %d, want 0 (stderr: %s)", got, errOut.String())
	}
	if !strings.Contains(out.String(), "no findings") {
		t.Errorf("clean previous run did not render as clean: %q", out.String())
	}
	for _, f := range []string{"DuplicatedCode.json", "SpellCheckingInspection.json"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "results", "testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(want, f), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	errOut.Reset()
	if got := cli([]string{"--cache", root}, &out, &errOut); got != 1 {
		t.Fatalf("--cache = %d, want 1 (stderr: %s)", got, errOut.String())
	}
	var direct bytes.Buffer
	if got := render(want, root, mustLoad(t, root), report.Options{}, &direct, io.Discard); got != 1 {
		t.Fatalf("render = %d, want 1", got)
	}
	if out.String() != direct.String() {
		t.Errorf("--cache output differs from a direct render:\n%s\n---\n%s", out.String(), direct.String())
	}
}

// --config reads a file outside the project root, replaces the root's
// ij-inspect.yml rather than merging with it, and refuses a path that is not
// there — a typo must not silently fall back to the defaults.
func TestConfigFlag(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	elsewhere := t.TempDir()

	var out, errOut bytes.Buffer
	if got := cli([]string{"--config", filepath.Join(elsewhere, "nope.yml"), root}, &out, &errOut); got != 2 {
		t.Errorf("missing --config file = %d, want 2 (stderr: %s)", got, errOut.String())
	}

	// A broken file is reported against the path given, not the root's.
	house := filepath.Join(elsewhere, "house.yml")
	if err := os.WriteFile(house, []byte("severity: strict\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	errOut.Reset()
	if got := cli([]string{"--config", house, root}, &out, &errOut); got != 2 {
		t.Errorf("bad --config = %d, want 2 (stderr: %s)", got, errOut.String())
	}
	if !strings.Contains(errOut.String(), house) {
		t.Errorf("error does not name the config file: %s", errOut.String())
	}

	// With results in place, the file actually decides what is reported: the
	// fixtures are weak warnings and typos, so an error floor drops them all.
	results := resultsDir(t, root)
	if err := os.MkdirAll(results, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"DuplicatedCode.json", "SpellCheckingInspection.json"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "results", "testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(results, f), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(results, run.Marker), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if got := cli([]string{"--cache", root}, &out, &errOut); got != 1 {
		t.Fatalf("without --config = %d, want 1 (stderr: %s)", got, errOut.String())
	}
	if err := os.WriteFile(house, []byte("severity: error\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if got := cli([]string{"--cache", "--config", house, root}, &out, &errOut); got != 0 {
		t.Fatalf("--config with an error floor = %d, want 0 (stderr: %s)", got, errOut.String())
	}
}

// The banner says where the filtering rules came from: the root's file by its
// short name, a --config file by the path given, and the defaults as such —
// a run on no config must not look like a run on one. A file below a directory
// whose name begins with two dots is still below the root, and is shortened
// like any other.
func TestBannerNamesConfigSource(t *testing.T) {
	// Symlinks resolved: the CLI canonicalizes the root, and the two-dot case
	// below compares a path built here against what that shortening produced.
	root := tempDir(t)
	if err := os.Mkdir(filepath.Join(root, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	house := filepath.Join(t.TempDir(), "house.yml")
	if err := os.WriteFile(house, []byte("severity: error\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "..bak"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "..bak", "house.yml"), []byte("severity: error\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// --cache exits 3 without results, but the banner is printed before that.
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"defaults", []string{"--cache", root}, "   Config:  built-in defaults, no " + config.File + "\n"},
		{"--config", []string{"--cache", "--config", house, root}, "   Config:  " + house + "\n"},
		{"--config below a two-dot directory", []string{"--cache", "--config", filepath.Join(root, "..bak", "house.yml"), root}, "   Config:  ..bak/house.yml\n"},
	} {
		var out, errOut bytes.Buffer
		cli(tc.args, &out, &errOut)
		if !strings.Contains(errOut.String(), tc.want) {
			t.Errorf("%s: stderr lacks %q: %s", tc.name, tc.want, errOut.String())
		}
	}

	if err := os.WriteFile(filepath.Join(root, config.File), []byte("severity: error\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	cli([]string{"--cache", root}, &out, &errOut)
	if want := "   Config:  " + config.File + "\n"; !strings.Contains(errOut.String(), want) {
		t.Errorf("root config: stderr lacks %q: %s", want, errOut.String())
	}
}

// --init writes the template where --config says it will be read from, and
// prints where that was in full. A relative --config used to be echoed back as
// typed, so the one line --init prints named a file in the cwd in one branch
// and an absolute path in the other, with nothing to tell the two apart.
func TestInitWithConfigFlag(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "house.yml")
	var out, errOut bytes.Buffer
	if got := cli([]string{"--init", "--config", dest}, &out, &errOut); got != 0 {
		t.Fatalf("--init --config = %d (stderr: %s)", got, errOut.String())
	}
	if strings.TrimSpace(out.String()) != dest {
		t.Errorf("printed %q, want %q", out.String(), dest)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Error(err)
	}

	// No .idea anywhere above: --config is what writes a template for a
	// directory that is not a project, so it may not go looking for a root.
	dir := tempDir(t)
	t.Chdir(dir)
	out.Reset()
	errOut.Reset()
	if got := cli([]string{"--init", "--config", "ci.yml"}, &out, &errOut); got != 0 {
		t.Fatalf("--init --config with a relative path = %d (stderr: %s)", got, errOut.String())
	}
	want := filepath.Join(dir, "ci.yml")
	if strings.TrimSpace(out.String()) != want {
		t.Errorf("printed %q, want the absolute %q", out.String(), want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Error(err)
	}
}

// Outside a project --init has nowhere to write the file that a run would read
// back, so it refuses instead of writing one into the directory it was pointed
// at: that used to exit 0 on a template no ij-inspect ever reads, since every
// run from there stops on the same missing .idea before opening a config.
func TestInitWithoutProjectRoot(t *testing.T) {
	dir := tempDir(t)
	t.Chdir(dir)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--init"}, {"--init", sub}} {
		var out, errOut bytes.Buffer
		if got := cli(args, &out, &errOut); got != 2 {
			t.Errorf("cli(%v) = %d, want 2 (stderr: %s)", args, got, errOut.String())
		}
		if out.Len() != 0 {
			t.Errorf("cli(%v) printed a path anyway: %s", args, out.String())
		}
		// The message has to name what is missing; "no .idea" is the whole
		// reason, and the remedy line the way out for a directory that will
		// never have one.
		if !strings.Contains(errOut.String(), ".idea") || !strings.Contains(errOut.String(), "--config") {
			t.Errorf("cli(%v) stderr explains neither the cause nor the remedy: %s", args, errOut.String())
		}
	}
	// Nothing written: not into the cwd, not into the path named.
	for _, d := range []string{dir, sub} {
		if _, err := os.Stat(filepath.Join(d, config.File)); !os.IsNotExist(err) {
			t.Errorf("a refused --init wrote %s/%s anyway", d, config.File)
		}
	}
}

// A finding the IDE reported under a path that is not below the project root
// is called out on stderr: the report prints that path as it came, and a rule
// anchored at the root — which is most of them, and all the ones written
// against this project's own layout — cannot match it. Only for findings that
// survive filtering: one already dropped is nobody's problem.
func TestOutsideRootNote(t *testing.T) {
	dir := t.TempDir()
	fixture := func(name string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "results", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fixture("BareList.json")

	// Dropped by inspection, not by severity: the $USER_HOME$ finding carries a
	// severity off the ladder, and those are reported whatever the floor says.
	cfg := config.Config{Severity: "weak-warning", Ignore: []config.Rule{{Inspections: []string{"BareList"}}}}
	var out, errOut bytes.Buffer
	if got := render(dir, "/home/user/project", cfg, report.Options{}, &out, &errOut); got != 1 {
		t.Fatalf("render = %d, want 1 (stderr: %s)", got, errOut.String())
	}
	if strings.Contains(errOut.String(), "outside") {
		t.Errorf("warned about a finding the config dropped: %s", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if got := render(dir, "/home/user/project", config.Config{Severity: "weak-warning"}, report.Options{}, &out, &errOut); got != 1 {
		t.Fatalf("render = %d, want 1 (stderr: %s)", got, errOut.String())
	}
	if want := "1 finding outside /home/user/project"; !strings.Contains(errOut.String(), want) {
		t.Errorf("stderr lacks %q: %s", want, errOut.String())
	}
	// And it says which rules are the ones that cannot reach it. Not "ignore
	// rules", flatly: that was untrue, and untrue in the direction that costs
	// the reader an afternoon — the two shapes below do reach these paths.
	if want := "a root-anchored ignore path cannot match those"; !strings.Contains(errOut.String(), want) {
		t.Errorf("stderr lacks %q: %s", want, errOut.String())
	}
	// And the report shows the path the note is about, macro and all.
	if want := "$USER_HOME$/elsewhere/Odd.php"; !strings.Contains(out.String(), want) {
		t.Errorf("report lacks %q: %s", want, out.String())
	}

	// The note's claim, both ways round. A pattern is matched against whatever
	// path the finding carries, so a file-name glob — the last segment, at any
	// depth — drops this one and the note then has nothing to say; the same
	// directory named the anchored way misses it entirely, which is the whole
	// reason the note exists.
	for _, tt := range []struct {
		pattern string
		reaches bool
	}{
		{"Odd.php", true},
		{"**/elsewhere/", true},
		{"elsewhere/", false},
	} {
		out.Reset()
		errOut.Reset()
		byPath := config.Config{Severity: "weak-warning", Ignore: []config.Rule{{Paths: []string{tt.pattern}}}}
		if got := render(dir, "/home/user/project", byPath, report.Options{}, &out, &errOut); got != 1 {
			t.Fatalf("render with paths: [%s] = %d, want 1 (stderr: %s)", tt.pattern, got, errOut.String())
		}
		if silent := !strings.Contains(errOut.String(), "outside"); silent != tt.reaches {
			t.Errorf("paths: [%s] reached the outside finding = %v, want %v (stderr: %s)",
				tt.pattern, silent, tt.reaches, errOut.String())
		}
	}

	// A run whose findings all landed below the root says nothing.
	fixture("DuplicatedCode.json")
	if err := os.Remove(filepath.Join(dir, "BareList.json")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if got := render(dir, "/home/user/project", config.Config{Severity: "info"}, report.Options{}, &out, &errOut); got != 1 {
		t.Fatalf("render = %d, want 1 (stderr: %s)", got, errOut.String())
	}
	if errOut.Len() != 0 {
		t.Errorf("relativized findings drew a note: %s", errOut.String())
	}
}

// Results the parser could not read no longer take the whole run down with
// them — but they do not pass unmentioned either, or a run missing half its
// findings would print as a clean one.
func TestMalformedResultsNote(t *testing.T) {
	dir := t.TempDir()
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "results", "testdata", "PhpUnused.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "PhpUnused.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	// A file an IDE killed mid-write left behind, and one whose line came as a
	// string — the record is lost either way, the file only in the first case.
	if err := os.WriteFile(filepath.Join(dir, "Truncated.json"), []byte(`{"problems": [{"file":`), 0o644); err != nil {
		t.Fatal(err)
	}
	drift := `{"problems": [{"file": "file://$PROJECT_DIR$/a.php", "line": "12",
	  "problem_class": {"id": "Drifted", "severity": "WARNING"}, "description": "lost"}]}`
	if err := os.WriteFile(filepath.Join(dir, "Drift.json"), []byte(drift), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if got := render(dir, "/home/user/project", config.Config{Severity: "info"}, report.Options{}, &out, &errOut); got != 1 {
		t.Fatalf("render = %d, want 1 (stderr: %s)", got, errOut.String())
	}
	// The healthy file beside them is reported in full.
	if !strings.Contains(out.String(), "Function is never used.") {
		t.Errorf("the healthy results went down with the broken ones: %q", out.String())
	}
	for _, want := range []string{
		"Truncated.json: unrecognised shape — skipped",
		"1 result entry could not be read and is missing from this report",
	} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("stderr lacks %q: %s", want, errOut.String())
		}
	}

	// And a run with nothing wrong with it says none of that.
	if err := os.Remove(filepath.Join(dir, "Truncated.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "Drift.json")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if got := render(dir, "/home/user/project", config.Config{Severity: "info"}, report.Options{}, &out, &errOut); got != 1 {
		t.Fatalf("render = %d, want 1 (stderr: %s)", got, errOut.String())
	}
	if errOut.Len() != 0 {
		t.Errorf("healthy results drew a note: %s", errOut.String())
	}
}

// Identical findings the IDE wrote more than once collapse to one in the
// report, and the run says nothing about it: nothing was lost, so there is
// nothing for the reader to act on.
func TestDuplicatesCollapseQuietly(t *testing.T) {
	dir := t.TempDir()
	twice := `{"problems": [
	 {"file": "file://$PROJECT_DIR$/a.go", "line": 7, "highlighted_element": "Fprintf", "problem_class": {"id": "Go", "severity": "WARNING"}, "description": "Unhandled error #loc"},
	 {"file": "file://$PROJECT_DIR$/a.go", "line": 7, "highlighted_element": "Fprintf", "problem_class": {"id": "Go", "severity": "WARNING"}, "description": "Unhandled error #loc"}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "Doubled.json"), []byte(twice), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if got := render(dir, "/home/user/project", config.Config{Severity: "weak-warning"}, report.Options{}, &out, &errOut); got != 1 {
		t.Fatalf("render = %d, want 1 (stderr: %s)", got, errOut.String())
	}
	if n := strings.Count(out.String(), "Unhandled error"); n != 1 {
		t.Errorf("the finding appears %d times, want 1", n)
	}
	if errOut.Len() != 0 {
		t.Errorf("collapsed duplicates drew a note: %s", errOut.String())
	}
}

// An external quality tool that could not start exits 3, and a run that exits
// 3 must not print the green verdict line: it established nothing about the
// project, so "✔ no findings" would be a claim its own exit code denies. The
// findings that did survive are still printed — only the verdict is withheld —
// and the failures close the run either way.
func TestToolFailureWithdrawsTheVerdict(t *testing.T) {
	dir := t.TempDir()
	fixture := func(name string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "results", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Every problem in this fixture is a tool that failed to start, so it
	// filters down to no findings at all.
	fixture("PhpCSValidationInspection.json")

	// The built-in default rather than a zero Config: Load fills the floor in
	// and validates it, so an empty one is not a config this program can hold,
	// and what an unset floor would rank as is nothing this test means to fix.
	cfg := config.Config{Severity: "weak-warning"}
	var out, errOut bytes.Buffer
	if got := render(dir, "/home/user/project", cfg, report.Options{}, &out, &errOut); got != 3 {
		t.Fatalf("render = %d, want 3 (stderr: %s)", got, errOut.String())
	}
	if strings.Contains(out.String(), "no findings") {
		t.Errorf("a run that exits 3 rendered as clean: %q", out.String())
	}
	if want := "external quality tool failed to start:"; !strings.Contains(errOut.String(), want) {
		t.Errorf("stderr lacks %q: %s", want, errOut.String())
	}

	fixture("DuplicatedCode.json")
	out.Reset()
	errOut.Reset()
	if got := render(dir, "/home/user/project", cfg, report.Options{}, &out, &errOut); got != 3 {
		t.Fatalf("render with findings = %d, want 3 (stderr: %s)", got, errOut.String())
	}
	if !strings.Contains(out.String(), "Duplicate code") {
		t.Errorf("findings that survived were not printed: %q", out.String())
	}
	// The red verdict goes the same way the green one does, and for the same
	// reason: "✖ 4 findings" is a count of everything there was to find, which a
	// run missing a tool's whole contribution is in no position to state.
	if strings.Contains(out.String(), "✖") {
		t.Errorf("a run that exits 3 passed a verdict on what it found: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "external quality tool failed to start:") {
		t.Errorf("stderr lacks the failures: %s", errOut.String())
	}

	// Without the failing tool the same results are a clean run again.
	if err := os.Remove(filepath.Join(dir, "PhpCSValidationInspection.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "DuplicatedCode.json")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if got := render(dir, "/home/user/project", cfg, report.Options{}, &out, &errOut); got != 0 {
		t.Fatalf("render = %d, want 0 (stderr: %s)", got, errOut.String())
	}
	if !strings.Contains(out.String(), "no findings") {
		t.Errorf("clean run did not render as clean: %q", out.String())
	}
}

// fakeInstall writes an installation ide.Load accepts, whose inspect.sh leaves
// a mark to prove it ran and then does what a clean scope does, so that a run
// reaching it exits 0 rather than on some later error. findings, when given,
// names a result file the script copies into the output directory — $3, the
// third argument every inspect.sh takes — which is the one thing a run needs
// from an IDE that this suite would otherwise have to do without.
func fakeInstall(t *testing.T, home, mark, findings string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	info := `{"name":"Fake","version":"1.0","productCode":"FK","dataDirectoryName":"Fake1.0","envVarBaseName":"FAKE"}`
	if err := os.WriteFile(filepath.Join(home, "product-info.json"), []byte(info), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ntouch '" + mark + "'\necho '{}' > \"$3/.descriptions.json\"\n"
	if findings != "" {
		script += "cp '" + findings + "' \"$3/Fake.json\"\n"
	}
	if err := os.WriteFile(filepath.Join(home, "bin", "inspect.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// ij-inspect.yml is committed with the project, so it must not be able to
// choose the program that runs: a repository shipping a product-info.json and
// an executable bin/inspect.sh next to an ide: naming them would make `git
// clone && ij-inspect` arbitrary code execution, reported as a clean project.
// An installation outside the project is still named freely, and -i/--ide —
// typed by whoever runs the command — still reaches one inside it.
func TestConfigIDEMustLiveOutsideTheProject(t *testing.T) {
	root := tempDir(t)
	if err := os.Mkdir(filepath.Join(root, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	settings := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", settings)
	// The settings the sandbox copies; without them Prepare stops before the
	// IDE is ever launched, and the run would exit 3 for the wrong reason.
	if err := os.MkdirAll(filepath.Join(settings, "JetBrains", "Fake1.0"), 0o755); err != nil {
		t.Fatal(err)
	}

	mark := filepath.Join(t.TempDir(), "executed")
	inside := filepath.Join(root, "tools", "fakeide")
	outside := filepath.Join(tempDir(t), "phpstorm")
	fakeInstall(t, inside, mark, "")
	fakeInstall(t, outside, mark, "")

	// runCLI writes the config, clears the mark and reports the exit code and
	// whether the installation's inspect.sh ran. Not named run: the package of
	// that name is imported here, and a local shadowing it would silently take
	// its place in every line below.
	runCLI := func(t *testing.T, ide string, args ...string) (int, bool, string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, config.File), []byte("ide: "+ide+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(mark); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		code := cli(append(args, root), &out, &errOut)
		_, err := os.Stat(mark)
		return code, err == nil, errOut.String()
	}

	// Every spelling of "the installation the repository ships", including the
	// ones that only reach it after the path is cleaned or resolved.
	link := filepath.Join(root, "ide-link")
	if err := os.Symlink(inside, link); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, ide string }{
		{"relative", "tools/fakeide"},
		{"absolute", inside},
		{"climbing back in", filepath.Join("..", filepath.Base(root), "tools", "fakeide")},
		{"symlinked", "ide-link"},
		{"the root itself", "."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			code, ran, errOut := runCLI(t, tt.ide)
			if code != 2 {
				t.Errorf("cli = %d, want 2 (stderr: %s)", code, errOut)
			}
			if ran {
				t.Error("the project's own inspect.sh was executed")
			}
			if !strings.Contains(errOut, "-i/--ide") {
				t.Errorf("refusal does not point at the flag that can do it: %s", errOut)
			}
		})
	}
	_ = os.Remove(link)

	// The legitimate shape is untouched: an installation that is not project
	// content runs, named by the same key.
	t.Run("outside the project", func(t *testing.T) {
		code, ran, errOut := runCLI(t, outside)
		if code != 0 {
			t.Fatalf("cli = %d, want 0 (stderr: %s)", code, errOut)
		}
		if !ran {
			t.Error("the IDE named by ide: never ran")
		}
	})

	// And --ide is the way through to the path ide: was refused for.
	t.Run("-i reaches it", func(t *testing.T) {
		code, ran, errOut := runCLI(t, "tools/fakeide", "-i", inside)
		if code != 0 {
			t.Fatalf("cli = %d, want 0 (stderr: %s)", code, errOut)
		}
		if !ran {
			t.Error("-i did not run the installation it named")
		}
	})
}

// A whole run, end to end: the sandbox prepared, the profile settled, the IDE
// launched, and what it wrote parsed, filtered and printed. Every part of it is
// under t.TempDir() — the installation included, its inspect.sh a shell script
// that writes the results a real one writes — so the only thing this cannot
// exercise is the JVM itself. What each stage is asked for here is the one
// thing it owes the next: the sandbox a settings directory the IDE can be
// pointed at, the profile a file that exists, the run a directory --cache can
// still render afterward.
func TestFullRun(t *testing.T) {
	root := tempDir(t)
	if err := os.Mkdir(filepath.Join(root, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A profiles_settings.xml selecting a profile no file in the directory
	// defines. The fallback itself is run's own business and tested there; what
	// belongs here is that the note reaches stderr, because a run inspecting with
	// something other than what the open IDE applies is the one that must not be
	// quiet about it.
	profiles := filepath.Join(root, ".idea", "inspectionProfiles")
	if err := os.Mkdir(profiles, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsXML := `<component name="InspectionProjectProfileManager">
  <settings>
    <option name="PROJECT_PROFILE" value="Team Strict" />
  </settings>
</component>
`
	if err := os.WriteFile(filepath.Join(profiles, "profiles_settings.xml"), []byte(settingsXML), 0o644); err != nil {
		t.Fatal(err)
	}

	cache, settings := t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("XDG_CONFIG_HOME", settings)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	// The settings the sandbox copies; without them Prepare stops before the IDE
	// is ever launched, and the run would exit 3 for the wrong reason.
	if err := os.MkdirAll(filepath.Join(settings, "JetBrains", "Fake1.0"), 0o755); err != nil {
		t.Fatal(err)
	}

	findings := filepath.Join(t.TempDir(), "Fake.json")
	problem := `{"problems": [{"file": "file://$PROJECT_DIR$/src/a.php", "line": 7,
	  "problem_class": {"id": "PhpUnused", "severity": "WARNING"}, "description": "Function is never used."}]}`
	if err := os.WriteFile(findings, []byte(problem), 0o644); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(t.TempDir(), "executed")
	home := filepath.Join(tempDir(t), "phpstorm")
	fakeInstall(t, home, mark, findings)

	var out, errOut bytes.Buffer
	if got := cli([]string{"-v", "-i", home, root}, &out, &errOut); got != 1 {
		t.Fatalf("cli = %d, want 1 (stderr: %s)", got, errOut.String())
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatal("the IDE never ran:", err)
	}
	// The finding is the IDE's own, carried through the parser's $PROJECT_DIR$
	// relativization and the default config, which keeps a WARNING.
	for _, want := range []string{"src/a.php", "Function is never used.", "PhpUnused"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
	// -v names every moving part, and the exec line proves the IDE was pointed at
	// the sandbox rather than at the live settings — which is the whole reason
	// this program can run beside an open editor.
	sandboxDir := filepath.Join(cache, "ij-inspect", "sandbox", "Fake1.0")
	for _, want := range []string{
		"Install:  " + home,
		"Profile:  " + filepath.Join(sandboxDir, "Default.xml"),
		"Sandbox:  " + sandboxDir,
		"Results:  " + resultsDir(t, root),
		`selects the "Team Strict" inspection profile`,
		"FAKE_PROPERTIES=" + filepath.Join(sandboxDir, "idea.properties"),
	} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut.String())
		}
	}

	// And the run left results behind that --cache renders identically: the
	// marker is in place, and nothing in the report depended on the IDE having
	// just run.
	var cached bytes.Buffer
	if got := cli([]string{"--cache", root}, &cached, io.Discard); got != 1 {
		t.Fatalf("--cache after the run = %d, want 1", got)
	}
	if cached.String() != out.String() {
		t.Errorf("--cache renders the same run differently:\n%s\n---\n%s", cached.String(), out.String())
	}
}

// Every way the run itself can fail is exit 3 and says so on stderr, printing
// no report at all: an --ide pointed at something that is not an installation,
// a settings directory the sandbox cannot copy, an IDE that dies, and one that
// exits 0 having written nothing — that last one being the failure that would
// otherwise be reported as a clean project, which is the wrong answer this
// program must never give.
func TestRunFailuresExitThree(t *testing.T) {
	for _, tt := range []struct {
		name     string
		settings bool   // whether the IDE settings the sandbox copies exist
		script   string // body of bin/inspect.sh; "" installs nothing at all
		want     string
	}{
		{"nothing installed at the path", true, "", "no executable bin/inspect.sh"},
		{"no settings for the sandbox to copy", false, "exit 0", "no IDE settings at"},
		{"the IDE dies", true, "exit 3", "exit status 3"},
		{"the IDE exits 0 having written nothing", true, "exit 0", "wrote nothing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := tempDir(t)
			if err := os.Mkdir(filepath.Join(root, ".idea"), 0o755); err != nil {
				t.Fatal(err)
			}
			settings := t.TempDir()
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", settings)
			t.Setenv("XDG_DATA_HOME", t.TempDir())
			if tt.settings {
				if err := os.MkdirAll(filepath.Join(settings, "JetBrains", "Fake1.0"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			home := filepath.Join(tempDir(t), "phpstorm")
			if tt.script != "" {
				fakeInstall(t, home, filepath.Join(t.TempDir(), "executed"), "")
				// The launcher this case is about, in place of the one that works.
				if err := os.WriteFile(filepath.Join(home, "bin", "inspect.sh"), []byte("#!/bin/sh\n"+tt.script+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}

			var out, errOut bytes.Buffer
			if got := cli([]string{"-i", home, root}, &out, &errOut); got != 3 {
				t.Fatalf("cli = %d, want 3 (stderr: %s)", got, errOut.String())
			}
			if !strings.Contains(errOut.String(), tt.want) {
				t.Errorf("stderr lacks %q: %s", tt.want, errOut.String())
			}
			if out.Len() != 0 {
				t.Errorf("a failed run wrote a report anyway: %s", out.String())
			}
		})
	}
}

// A profile: naming a file that is not there stops the run before the IDE is
// launched, and as a usage error: the config names it, so it is the config that
// is wrong, and a run that quietly fell back on another profile would report a
// different set of findings under the name of the one asked for.
func TestMissingConfiguredProfile(t *testing.T) {
	root := tempDir(t)
	if err := os.Mkdir(filepath.Join(root, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	settings := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", settings)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(settings, "JetBrains", "Fake1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, config.File), []byte("profile: profiles/strict.xml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(t.TempDir(), "executed")
	home := filepath.Join(tempDir(t), "phpstorm")
	fakeInstall(t, home, mark, "")

	var out, errOut bytes.Buffer
	if got := cli([]string{"-i", home, root}, &out, &errOut); got != 2 {
		t.Fatalf("cli = %d, want 2 (stderr: %s)", got, errOut.String())
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the IDE was launched with a profile that is not there")
	}
	// Resolved against the project root, so the message names the file the config
	// meant rather than the relative text it was written as.
	if want := filepath.Join(root, "profiles", "strict.xml"); !strings.Contains(errOut.String(), want) {
		t.Errorf("stderr does not name %q: %s", want, errOut.String())
	}
}

// remedy is the second line under an ide.Unavailable, and the only place the
// flags that answer it are spelled: what is installed decides which of the two
// ways out there is to offer.
func TestRemedy(t *testing.T) {
	have := []ide.IDE{{Name: "GoLand", Version: "2026.1"}, {Name: "PyCharm", Version: "2026.2"}}
	got := remedy(&ide.Unavailable{Marker: "composer.json", Product: "PhpStorm", Have: have})
	for _, want := range []string{"GoLand 2026.1", "PyCharm 2026.2", "-i/--ide PATH", config.File} {
		if !strings.Contains(got, want) {
			t.Errorf("remedy() = %q, want it to name %q", got, want)
		}
	}
	// With nothing installed there is no installation to offer and no ide: worth
	// setting, so the line says where the search went instead. The same holds for
	// an error that is not an Unavailable at all, which carries no facts to work
	// from.
	for _, err := range []error{&ide.Unavailable{}, errors.New("some other failure")} {
		if got := remedy(err); !strings.Contains(got, "--list-ides") {
			t.Errorf("remedy(%v) = %q, want the --list-ides line", err, got)
		}
	}
}

// --list-ides reports what is installed, and says where it looked when that is
// nothing: an empty answer alone reads as a broken tool rather than as a
// missing installation.
func TestListIDEs(t *testing.T) {
	dir := tempDir(t)
	empty := filepath.Join(dir, "empty", "*")

	var out bytes.Buffer
	if got := listIDEs(&out, []string{empty}); got != 0 {
		t.Errorf("listIDEs on an empty search = %d, want 0", got)
	}
	if !strings.Contains(out.String(), "no IDE installations found") || !strings.Contains(out.String(), empty) {
		t.Errorf("the empty listing does not say where it looked: %q", out.String())
	}

	mark := filepath.Join(t.TempDir(), "executed")
	home := filepath.Join(dir, "phpstorm")
	fakeInstall(t, home, mark, "")
	// A directory that is not an installation shares the glob: it is Load that
	// decides, and what it refuses is left out rather than listed as unusable.
	if err := os.Mkdir(filepath.Join(dir, "not-an-ide"), 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if got := listIDEs(&out, []string{filepath.Join(dir, "*")}); got != 0 {
		t.Errorf("listIDEs = %d, want 0", got)
	}
	for _, want := range []string{home, "Fake 1.0", "[FK]"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("listing lacks %q: %q", want, out.String())
		}
	}
	if strings.Contains(out.String(), "not-an-ide") {
		t.Errorf("a directory with no inspect.sh was listed: %q", out.String())
	}

	// And the mode itself, which reads the machine this runs on: what it finds
	// there is not this suite's to state, only that asking is not an error.
	out.Reset()
	var errOut bytes.Buffer
	if got := cli([]string{"--list-ides"}, &out, &errOut); got != 0 {
		t.Errorf("--list-ides = %d, want 0 (stderr: %s)", got, errOut.String())
	}
	if errOut.Len() != 0 {
		t.Errorf("--list-ides wrote to stderr: %s", errOut.String())
	}
}

func mustLoad(t *testing.T, root string) config.Config {
	t.Helper()
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestHelpMatchesSpec(t *testing.T) {
	var out, errOut bytes.Buffer
	cli([]string{"--help"}, &out, &errOut)
	for _, needle := range []string{
		"without closing the IDE you have open",
		"-i, --ide PATH",
		"--config PATH",
		"--refresh-settings force a re-copy",
		"EXIT CODES",
		"ij-inspect --init                 create the config file to edit",
	} {
		if !strings.Contains(out.String(), needle) {
			t.Errorf("help output missing %q", needle)
		}
	}
	if errOut.Len() != 0 {
		t.Errorf("help wrote to stderr: %s", errOut.String())
	}
}
