// Package ide finds installed IntelliJ-platform IDEs and picks one for a project.
// Everything product-specific comes from the installation's product-info.json;
// there is deliberately no per-IDE code.
package ide

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Chi-teck/ij-inspect/internal/xdg"
)

type IDE struct {
	Home        string // installation root, e.g. /opt/phpstorm
	Name        string // "PhpStorm"
	Version     string // "2026.2.1"
	ProductCode string // "PS"
	DataDir     string // dataDirectoryName, e.g. "PhpStorm2026.2"
	EnvVarBase  string // envVarBaseName, e.g. "PHPSTORM"
}

// DefaultGlobs lists the locations searched for IDE installations. The two
// home-relative patterns are dropped rather than guessed when their base is
// unknown: joined onto "" they would silently search the current directory.
func DefaultGlobs() []string {
	globs := []string{
		"/opt/*",
		"/usr/share/*",
		"/snap/*/current",
	}
	if data, err := xdg.DataHome(); err == nil {
		globs = append(globs, filepath.Join(escapeGlob(data), "JetBrains", "Toolbox", "apps", "*"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		globs = append(globs, filepath.Join(escapeGlob(home), "opt", "*"))
	}
	return globs
}

// escapeGlob backslash-escapes the characters filepath.Match reads as syntax,
// so that a directory spliced into a pattern is matched as the literal text it
// is. A home of /home/pat[1] otherwise joins into /home/pat[1]/opt/*, where
// [1] is a one-character class: Glob looks in /home/pat1, finds nothing, and
// returns no matches and no error at all. Every discovery under $HOME and
// $XDG_DATA_HOME disappears, and the only symptom is "no IDE installation
// found" on a machine that has one installed. It is the same misreading of a
// '[' in a user-controlled path that match() avoids, by matching entry names
// instead of globbing a joined one.
//
// Escaping the prefix rather than walking it with os.ReadDir keeps Discover to
// one code path: /snap/*/current carries its wildcard in the middle, so
// splitting patterns into a literal parent and a matchable final element would
// not cover the ones we have. The escape is Unix syntax, which is what
// path/filepath speaks here and all this package is built for; on Windows a
// backslash is the separator and escapes nothing.
func escapeGlob(dir string) string {
	return globEscaper.Replace(dir)
}

// ']' is deliberately absent: outside a class filepath.Match takes it for an
// ordinary character, and only the openers and the escape itself are syntax.
var globEscaper = strings.NewReplacer(`*`, `\*`, `?`, `\?`, `[`, `\[`, `\`, `\\`)

// Discover returns every IDE installation found under the glob patterns, once
// each: /opt/phpstorm symlinked to /opt/phpstorm-2026.2 is one install, and so
// is a directory two patterns both reach. The path as globbed is kept, which
// for the pair above is the stable symlink — also the path a user would type
// into -i or ide:.
func Discover(globs []string) []IDE {
	var ides []IDE
	seen := map[string]bool{}
	for _, g := range globs {
		matches, _ := filepath.Glob(g)
		for _, dir := range matches {
			key, err := filepath.EvalSymlinks(dir)
			if err != nil {
				// Dangling or unreadable; Load fails on it a line later anyway.
				key = dir
			}
			if seen[key] {
				continue
			}
			if ide, err := Load(dir); err == nil {
				seen[key] = true
				ides = append(ides, ide)
			}
		}
	}
	return ides
}

// Load reads an installation root. It fails unless both product-info.json and an
// executable bin/inspect.sh are present.
//
// A regular file, not merely something carrying an execute bit: a directory
// wears 0755 like any other, so the mode alone let a directory named
// bin/inspect.sh stand in for the launcher, and Discover would offer the
// enclosing directory as an IDE to run. The bits are still owner, group and
// other taken together rather than this user's own, which is the deliberate
// half of the check — separating them needs access(2) and the build-tag split
// Windows would then want, and it would trade a loud failure for a silent one:
// an inspect.sh nobody may run dies at exec with its path in the message
// (run.Inspect), where a stricter test here would drop the installation out of
// --list-ides with nothing said.
func Load(home string) (IDE, error) {
	fi, err := os.Stat(filepath.Join(home, "bin", "inspect.sh"))
	if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
		return IDE{}, fmt.Errorf("%s: no executable bin/inspect.sh", home)
	}
	raw, err := os.ReadFile(filepath.Join(home, "product-info.json"))
	if err != nil {
		return IDE{}, err
	}
	var info struct {
		Name              string `json:"name"`
		Version           string `json:"version"`
		ProductCode       string `json:"productCode"`
		DataDirectoryName string `json:"dataDirectoryName"`
		EnvVarBaseName    string `json:"envVarBaseName"`
		Launch            []struct {
			LauncherPath string `json:"launcherPath"`
		} `json:"launch"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return IDE{}, fmt.Errorf("%s/product-info.json: %w", home, err)
	}
	envBase := info.EnvVarBaseName
	if envBase == "" && len(info.Launch) > 0 {
		// Older releases may lack envVarBaseName; the launcher basename matches
		// it once the .sh extension those releases used is stripped.
		base := filepath.Base(info.Launch[0].LauncherPath)
		envBase = strings.ToUpper(strings.TrimSuffix(base, filepath.Ext(base)))
	}
	return IDE{
		Home:        home,
		Name:        info.Name,
		Version:     info.Version,
		ProductCode: info.ProductCode,
		DataDir:     info.DataDirectoryName,
		EnvVarBase:  envBase,
	}, nil
}

// markers maps a project's marker files to the products that can analyze it.
// A wrong IDE yields a nearly empty result, not an error, so order matters:
// the first marker found decides, and when neither the product nor one of its
// substitutes is installed the answer is an error rather than whatever else is
// on the machine. RustRover, CLion and Rider accept no substitute on purpose:
// IDEA has never shipped C++ or C#, and JetBrains moved Rust out of it into
// RustRover. IC appears only in the JVM row, as an edition, not a stand-in.
//
// The rows are ordered strongest signal first, where strength is how rarely a
// marker turns up in a repository written in something else. A build manifest
// is near proof — go.mod, composer.json, Cargo.toml, pom.xml and *.sln each
// name the language their own repository is built in and appear nowhere else —
// so those rows lead. Python's markers are weaker than they look:
// requirements.txt pins the Sphinx or pre-commit toolchain of repositories with
// no Python source at all, and pyproject.toml carries a ruff section in any of
// them, or the scikit-build glue of a C++ library whose CMakeLists.txt sits
// right beside it. Ranked above the JVM and CMake rows, as it was, the PyCharm
// row answered a Maven repository with a docs requirements.txt by demanding
// PyCharm; it now sits below every build manifest and above package.json alone,
// which is weaker still and which every commercial IDE covers anyway.
var markers = []struct {
	files   []string // basename patterns, matched against the root's entries
	product string   // named in the error when neither own nor alt is installed
	own     []string // the product's own codes: Professional and Community both count
	alt     []string // acceptable substitutes, in preference order; taking one earns a note
}{
	{[]string{"go.mod"}, "GoLand", []string{"GO"}, []string{"IU"}},
	{[]string{"composer.json"}, "PhpStorm", []string{"PS"}, []string{"IU"}},
	{[]string{"Gemfile", "*.gemspec"}, "RubyMine", []string{"RM"}, []string{"IU"}},
	{[]string{"Cargo.toml"}, "RustRover", []string{"RR"}, nil},
	{[]string{"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"}, "IntelliJ IDEA", []string{"IU", "IC"}, nil},
	{[]string{"*.sln", "*.csproj", "*.fsproj"}, "Rider", []string{"RD"}, nil},
	{[]string{"CMakeLists.txt"}, "CLion", []string{"CL"}, nil},
	{[]string{"pyproject.toml", "requirements.txt", "setup.py", "Pipfile"}, "PyCharm", []string{"PY", "PC"}, []string{"IU"}},
	{[]string{"package.json"}, "WebStorm", []string{"WS"}, jsCapable},
}

// JS/TS support ships in every commercial IDE, so package.json — the last
// marker, reached only when nothing more specific matched — takes any of them
// rather than insisting on WebStorm.
var jsCapable = []string{"IU", "PS", "PY", "GO", "RM", "CL", "RD", "RR"}

// Unavailable says no installed IDE can analyze the project: either nothing is
// installed, or a marker names a product that is not, or nothing named one and
// there is more than one candidate to choose between. It carries facts only —
// the remedy is CLI vocabulary and belongs to the caller.
type Unavailable struct {
	Marker  string // marker file that matched, "" when none did
	Product string // product it names, "" when none did
	Have    []IDE  // what is installed, in discovery order
}

func (e *Unavailable) Error() string {
	switch {
	case len(e.Have) == 0:
		return "no IDE installation found"
	case e.Product != "":
		return fmt.Sprintf("%s makes this a %s project; no %s installation was found", e.Marker, e.Product, e.Product)
	default:
		return "no marker file says which IDE to use"
	}
}

// Guess picks an installed IDE for the project's marker files. note is empty
// when a marker named the product that runs and no other marker lost by it;
// otherwise it says what was substituted and which languages the choice leaves
// unanalyzed, for the banner to print. The error is *Unavailable.
func Guess(project string, ides []IDE) (it IDE, note string, err error) {
	entries, _ := os.ReadDir(project) // unreadable root: no markers, same as an empty one
	for i, m := range markers {
		file, ok := match(m.files, entries)
		if !ok {
			continue
		}
		if own, ok := pick(m.own, ides); ok {
			return own, overruled(own, file, i+1, entries), nil
		}
		if sub, ok := pick(m.alt, ides); ok {
			note = "substituting for " + m.product
			// Two independent halves of one answer, and the substitution is the
			// one the banner's subject is about, so it leads.
			if lost := overruled(sub, file, i+1, entries); lost != "" {
				note += "; " + lost
			}
			return sub, note, nil
		}
		// The first marker found decides: falling through to the next one
		// would analyze a Python+JS repo with WebStorm, the same silent half
		// answer this refusal exists to prevent. Ordering the build manifests
		// above Python widens that refusal — a Maven repository whose only
		// Python is a docs requirements.txt, on a machine with PyCharm and no
		// IDEA, is an error where it used to be a PyCharm run — and that is the
		// point of it: PyCharm has nothing to say about Java, so the run would
		// come back clean on a repository nobody analyzed. remedy() names what
		// is installed, which makes running PyCharm anyway a decision its user
		// takes with -i/--ide rather than one this table takes for them.
		return IDE{}, "", &Unavailable{Marker: file, Product: m.product, Have: ides}
	}
	for _, ide := range ides {
		if ide.ProductCode == "IU" || ide.ProductCode == "IC" {
			return ide, "no marker file matched", nil
		}
	}
	// With one installation every policy returns it and --ide would name the
	// same path; with two, alphabetical order is a guess wearing an answer's
	// clothes.
	if len(ides) == 1 {
		return ides[0], "no marker file matched; the only install", nil
	}
	return IDE{}, "", &Unavailable{Have: ides}
}

// overruled names the markers below the one that decided — from is the index
// just past it — that also matched and that the IDE about to run cannot
// analyze. Order alone settles those collisions, and settles them without a
// word: a repository holding both go.mod and composer.json is analyzed by
// GoLand, which has nothing to say about PHP, and the empty PHP half of the
// report is indistinguishable from a clean one. This is the line that says
// which marker won and what winning cost, so the answer can be argued with
// rather than trusted.
//
// A row whose own or alt codes include the chosen IDE costs nothing and is
// left unsaid: PhpStorm reading the package.json beside a composer.json is
// what jsCapable is for, and IDEA reading the requirements.txt beside a
// pom.xml is a complete answer, not a compromise.
func overruled(it IDE, won string, from int, entries []os.DirEntry) string {
	var lost []string
	for _, m := range markers[from:] {
		file, ok := match(m.files, entries)
		if !ok || slices.Contains(m.own, it.ProductCode) || slices.Contains(m.alt, it.ProductCode) {
			continue
		}
		lost = append(lost, file+" ("+m.product+")")
	}
	if len(lost) == 0 {
		return ""
	}
	return won + " over " + strings.Join(lost, ", ")
}

// pick returns the first installed IDE whose code appears in codes, which are
// listed best first.
func pick(codes []string, ides []IDE) (IDE, bool) {
	for _, code := range codes {
		for _, ide := range ides {
			if ide.ProductCode == code {
				return ide, true
			}
		}
	}
	return IDE{}, false
}

// match reports the first entry name matching any of the patterns.
// filepath.Match on names rather than filepath.Glob on a joined path: a '['
// anywhere in the project path would otherwise be read as a character class.
func match(patterns []string, entries []os.DirEntry) (string, bool) {
	for _, p := range patterns {
		for _, e := range entries {
			if ok, err := filepath.Match(p, e.Name()); ok && err == nil {
				return e.Name(), true
			}
		}
	}
	return "", false
}

// FindRoot walks up from path to the directory holding .idea. sub is the part
// of path below the root, "" when path is the root itself.
func FindRoot(path string) (root, sub string, err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	// Canonicalize: under a symlinked cwd the IDE reports real paths, and every
	// $PROJECT_DIR$-relative path downstream stops matching.
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	for dir := abs; ; {
		if fi, err := os.Stat(filepath.Join(dir, ".idea")); err == nil && fi.IsDir() {
			rel, err := filepath.Rel(dir, abs)
			if err != nil {
				return "", "", err
			}
			if rel == "." {
				rel = ""
			}
			return dir, rel, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", fmt.Errorf("no .idea directory found walking up from %s", abs)
		}
		dir = parent
	}
}
