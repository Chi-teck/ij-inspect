package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Every shape a paths: pattern can take, including the two that a gitignore
// habit produces and that the documentation therefore has to answer for: a
// bare directory name, which names a file here, and a leading /, which is the
// anchor these patterns already have.
func TestMatchPath(t *testing.T) {
	tests := []struct {
		pattern, path string
		want          bool
	}{
		{"vendor/", "vendor/a.php", true},
		{"vendor/", "vendor/x/y/z.js", true},
		{"vendor/", "app/vendor/a.php", false},
		{"app/modules/*/tests/", "app/modules/acme/tests/t.php", true},
		{"app/modules/*/tests/", "app/modules/a/b/tests/t.php", false},
		{"**/*.min.js", "x.min.js", true},
		{"**/*.min.js", "a/b/x.min.js", true},
		{"**/*.min.js", "a/b/x.js", false},
		{"*.min.js", "x.min.js", true},
		{"*.min.js", "a/b/x.min.js", true},
		{"*.min.js", "a/b/x.js", false},
		{"openapi/js/", "openapi/js/redoc.standalone.js", true},
		{"openapi/js/", "app/openapi/js/redoc.standalone.js", false},

		// A pattern with no / is a file-name glob, so it names files and only
		// files: the gitignore reflex of writing vendor for the directory has
		// to keep meaning "a file called vendor", or *.min.js and *_test.go
		// would start swallowing whole trees whose directory happens to be
		// named that way. vendor/ is what the writer of vendor wanted.
		{"vendor", "vendor", true},
		{"vendor", "src/vendor", true},
		{"vendor", "vendor/a.php", false},
		{"vendor", "app/vendor/a.php", false},

		// A leading / is gitignore's way of anchoring at the root, which these
		// patterns are anchored at anyway. It has to be read as that anchor and
		// not handed to doublestar, which would match it against paths that
		// never begin with one and quietly drop nothing at all.
		{"/vendor/", "vendor/a.php", true},
		{"/vendor/", "vendor/x/y/z.js", true},
		{"/vendor/", "app/vendor/a.php", false},
		{"/openapi/js/", "openapi/js/redoc.standalone.js", true},
		{"/*.min.js", "a/b/x.min.js", true},

		// Nesting is never implied: **/ is what reaches a nested directory, and
		// it is why the vendored-paths rule --init writes is spelled with one.
		// A monorepo's packages/*/node_modules/ and a Drupal docroot/vendor/ are
		// as vendored as the root-level ones, and the prefix is all that reaches
		// them — while still not reaching a directory merely named like one.
		{"**/vendor/", "app/vendor/a.php", true},
		{"**/node_modules/", "packages/web/node_modules/x/y.js", true},
		{"**/vendor/", "myvendor/a.php", false},
	}
	for _, tt := range tests {
		if got := MatchPath(tt.pattern, tt.path); got != tt.want {
			t.Errorf("MatchPath(%q, %q) = %v, want %v", tt.pattern, tt.path, got, tt.want)
		}
	}
}

func TestMatchName(t *testing.T) {
	tests := []struct {
		pattern, name string
		want          bool
	}{
		{"Grazie*", "GrazieInspection", true},
		{"Grazie*", "GrazieInspectionRunner", true},
		{"Grazie*", "PhpUnused", false},
		{"DuplicatedCode", "DuplicatedCode", true},
	}
	for _, tt := range tests {
		if got := MatchName(tt.pattern, tt.name); got != tt.want {
			t.Errorf("MatchName(%q, %q) = %v, want %v", tt.pattern, tt.name, got, tt.want)
		}
	}
}

func load(t *testing.T, yaml string) (Config, error) {
	t.Helper()
	dir := t.TempDir()
	if yaml != "" {
		if err := os.WriteFile(filepath.Join(dir, File), []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Load(dir)
}

func TestLoadDefaults(t *testing.T) {
	for _, yaml := range []string{"", "# comments only\n"} {
		c, err := load(t, yaml)
		if err != nil {
			t.Fatal(err)
		}
		if c.Severity != "weak-warning" || len(c.Ignore) != 0 {
			t.Errorf("defaults wrong: %+v", c)
		}
	}
}

// The complete example from the spec must parse.
func TestLoadSpecExample(t *testing.T) {
	c, err := load(t, `
ide: /opt/phpstorm
profile: .idea/inspectionProfiles/Project_Default.xml
severity: weak-warning
ignore:
  - paths:
      - openapi/js/
      - "**/*.html.inc"
    reason: vendored Redoc bundle, 7543 findings
  - paths: [tests/, app/modules/*/tests/]
    inspections: [DuplicatedCode, PhpUnused]
    reason: fixtures repeat on purpose
  - inspections: ["Grazie*"]
  - paths: [app/legacy/]
    below: warning
    reason: frozen code, errors and warnings only
`)
	if err != nil {
		t.Fatal(err)
	}
	if c.IDE != "/opt/phpstorm" || len(c.Ignore) != 4 || c.Ignore[3].Below != "warning" {
		t.Errorf("parsed wrong: %+v", c)
	}
}

func TestLoadRejects(t *testing.T) {
	tests := []struct{ name, yaml, wantErr string }{
		{"unknown key", "severities: warning\n", "severities"},
		{"unknown rule key", "ignore:\n  - path: [a/]\n", "path"},
		{"empty rule", "ignore:\n  - reason: why not\n", "at least one of"},
		{"bad severity", "severity: strict\n", `"strict"`},
		{"bad below", "ignore:\n  - below: high\n", `"high"`},
		// The list that message offers has to be the three values below: can
		// actually take. It used to end "weak-warning or info" and the next check
		// then refused info, which reads as the tool contradicting itself rather
		// than as the one thing a floor cannot be.
		{"bad below lists only what below takes", "ignore:\n  - below: high\n", "is not error, warning or weak-warning"},
		{"below the floor", "ignore:\n  - paths: [legacy/]\n    below: info\n", "lowest severity"},
		{"bad pattern", "ignore:\n  - paths: [\"a[\"]\n", "bad pattern"},
	}
	for _, tt := range tests {
		_, err := load(t, tt.yaml)
		if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
			t.Errorf("%s: err = %v, want mention of %q", tt.name, err, tt.wantErr)
		}
		if err != nil && !strings.Contains(err.Error(), File) {
			t.Errorf("%s: error does not carry the file path: %v", tt.name, err)
		}
	}
}

// The --init template must itself load clean, and it is no longer only the
// defaults: with the built-in ignore list gone, the vendored-paths rule is a
// real rule in the file it writes, and it is the only thing standing between a
// first run on a project that vendors its dependencies and a report that is
// almost entirely other people's code. A test that accepted an empty ignore
// list would not notice it being dropped from the template.
func TestInit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, File)
	if err := Init(p); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir)
	if err != nil {
		t.Fatalf("template does not load: %v", err)
	}
	if c.Severity != "weak-warning" || len(c.Ignore) != 1 {
		t.Fatalf("template is not one rule at the default severity: %+v", c)
	}
	if !slices.Contains(c.Ignore[0].Paths, "**/vendor/") {
		t.Errorf("template's rule does not carry **/vendor/: %+v", c.Ignore[0])
	}
	if err := Init(p); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("second Init: err = %v, want refusal", err)
	}
}

// LoadFile is --config: any name, anywhere, and a missing file is an error
// rather than the silent defaults Load falls back to.
func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "house.yml")
	if err := os.WriteFile(p, []byte("severity: error\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Severity != "error" || len(c.Ignore) != 0 {
		t.Errorf("parsed wrong: %+v", c)
	}
	if _, err := LoadFile(filepath.Join(dir, "nope.yml")); err == nil {
		t.Error("missing file: err = nil, want an error")
	}
	// Validation is the same as Load's, and names the file it read.
	if err := os.WriteFile(p, []byte("severity: strict\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(p); err == nil || !strings.Contains(err.Error(), p) {
		t.Errorf("bad severity: err = %v, want one naming %s", err, p)
	}
}
