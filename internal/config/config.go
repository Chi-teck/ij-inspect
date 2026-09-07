// Package config reads ij-inspect.yml and implements its matching semantics.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"go.yaml.in/yaml/v3"
)

// Rule drops findings that match every key present. reason is documentation
// only; it is never matched on.
type Rule struct {
	Paths       []string `yaml:"paths"`
	Inspections []string `yaml:"inspections"`
	Below       string   `yaml:"below"`
	Reason      string   `yaml:"reason"`
}

type Config struct {
	// Source is the file this config was read from, empty when no file was
	// found and the built-in defaults apply. Not a config key.
	Source         string `yaml:"-"`
	IDE            string `yaml:"ide"`
	Profile        string `yaml:"profile"`
	Severity       string `yaml:"severity"`
	DefaultIgnores bool   `yaml:"default_ignores"`
	Ignore         []Rule `yaml:"ignore"`
}

// DefaultIgnorePaths is what default_ignores: true adds to every ignore list.
// Unlike a pattern you write yourself, which is anchored at the project root,
// these match at any depth: a monorepo's packages/*/node_modules/ and a
// Drupal docroot/vendor/ are as vendored as the root-level ones.
var DefaultIgnorePaths = []string{
	"**/vendor/", "**/node_modules/", "**/dist/", "**/build/", "**/third_party/", "**/*.min.js",
}

var severities = map[string]bool{"error": true, "warning": true, "weak-warning": true, "info": true}

// File is the config file name, looked up in the project root.
const File = "ij-inspect.yml"

// Load reads <root>/ij-inspect.yml. A missing file is not an error: the
// built-in defaults apply, and they also fill keys the file omits.
func Load(root string) (Config, error) {
	return read(filepath.Join(root, File), true)
}

// LoadFile reads the file named by --config. A missing one is an error here,
// unlike Load: a mistyped path must not silently run the defaults.
func LoadFile(path string) (Config, error) {
	return read(path, false)
}

func read(p string, optional bool) (Config, error) {
	c := Config{Severity: "weak-warning", DefaultIgnores: true}
	raw, err := os.ReadFile(p)
	if optional && os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return Config{}, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("%s: %v", p, err)
	}
	if err := c.validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %v", p, err)
	}
	c.Source = p
	return c, nil
}

func (c Config) validate() error {
	if !severities[c.Severity] {
		return fmt.Errorf("severity: %q is not error, warning, weak-warning or info", c.Severity)
	}
	for i, r := range c.Ignore {
		n := i + 1
		if len(r.Paths) == 0 && len(r.Inspections) == 0 && r.Below == "" {
			return fmt.Errorf("ignore rule %d: needs at least one of paths, inspections, below — an empty rule would drop everything", n)
		}
		// Three values, not the ladder's four: below: is a floor a finding has to
		// rank under, and nothing ranks under the bottom of the ladder — info is
		// rank 0 and every other severity, the ones results.Rank does not
		// recognize included, sits above it. So info passes the map of severities
		// and is then refused on its own, with the reason spelled out, and the
		// message above must not have offered it two lines earlier: a list that
		// names a value the next check rejects reads as a bug in the tool rather
		// than as the one thing below: cannot be.
		if r.Below != "" && !severities[r.Below] {
			return fmt.Errorf("ignore rule %d: below: %q is not error, warning or weak-warning", n, r.Below)
		}
		if r.Below == "info" {
			return fmt.Errorf("ignore rule %d: below: info is the lowest severity — nothing ranks under it, so the rule would never match", n)
		}
		for _, p := range append(append([]string{}, r.Paths...), r.Inspections...) {
			if !doublestar.ValidatePattern(p) {
				return fmt.Errorf("ignore rule %d: bad pattern %q", n, p)
			}
		}
	}
	return nil
}

// MatchPath matches a config pattern against a root-relative, /-separated
// file path. A trailing / implies /**; a pattern without any / is a file-name
// glob, matched against the last segment at any depth and so never against a
// directory; everything else is anchored at the project root, which a leading
// / may say redundantly.
func MatchPath(pattern, relpath string) bool {
	// Every pattern is anchored at the project root already, so a leading /
	// adds nothing — but it is how gitignore spells that anchor, so it is what
	// a hand reaches for, and doublestar reads it literally: /vendor/** is
	// matched against paths that never begin with a slash, so it matches
	// nothing, in any project, forever, and ValidatePattern has no complaint to
	// make about it. Dropping the slash is the only reading the pattern can
	// have been given, and it keeps a rule that looks right from being a rule
	// that drops nothing at all.
	pattern = strings.TrimPrefix(pattern, "/")
	if strings.HasSuffix(pattern, "/") {
		pattern += "**"
	} else if !strings.Contains(pattern, "/") {
		relpath = path.Base(relpath)
	}
	ok, _ := doublestar.Match(pattern, relpath)
	return ok
}

// MatchName matches an inspection-id glob like Grazie*.
func MatchName(pattern, name string) bool {
	ok, _ := doublestar.Match(pattern, name)
	return ok
}

const template = `# $schema: https://raw.githubusercontent.com/Chi-teck/ij-inspect/HEAD/ij-inspect.schema.json
# ij-inspect.yml — what to report. Committed with the project. Every key is
# optional; the commented examples below show all the rule shapes there are.

# Which IDE and which profile. Both optional. ide: names an installation
# outside the project: this file is committed, so it may not choose the program
# that runs — a path inside the project is refused, use -i/--ide for one there.
#ide: /opt/phpstorm            # otherwise guessed from marker files (go.mod, …)
#profile: .idea/inspectionProfiles/Project_Default.xml

# What counts as reportable at all. These are the defaults.
severity: weak-warning        # error | warning | weak-warning | info
default_ignores: true         # vendor/, node_modules/, dist/, build/ and
                              # third_party/ at any depth, plus **/*.min.js

# What to drop from the results. A finding is dropped when it matches any
# rule; within one rule, every key present must match. reason is
# documentation only — it is what keeps an ignore list reviewable later.
#
# paths are root-relative, and they are not gitignore lines: a trailing / is
# what names a directory — tests/ means tests/** — while a bare tests is a
# file-name glob like *.min.js and matches no directory at all. Neither one
# nests on its own; **/tests/ is what reaches a nested directory.
#ignore:
#  # Only paths — drop everything found there.
#  - paths:
#      - openapi/js/
#      - "**/*.html.inc"
#    reason: vendored bundle
#
#  # paths + inspections — drop those inspections only there.
#  - paths: [tests/]
#    inspections: [DuplicatedCode]
#    reason: fixtures repeat on purpose
#
#  # Only inspections — drop them everywhere.
#  - inspections: ["Grazie*"]
#
#  # below — a stricter floor for one area, without touching the global one.
#  - paths: [legacy/]
#    below: warning
#    reason: frozen code, errors and warnings only
`

// Init writes the commented template to p. Refuses to overwrite.
func Init(p string) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("%s already exists — delete it first if you want a fresh one", p)
		}
		return err
	}
	if _, err := f.WriteString(template); err != nil {
		_ = f.Close()
		return err
	}
	// Closed here rather than deferred and ignored: writing can still fail on
	// close — a full disk found late, a network filesystem flushing then — and
	// a template reported as written has to be one.
	return f.Close()
}
