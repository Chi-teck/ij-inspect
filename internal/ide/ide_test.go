package ide

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeInstall creates an IDE installation root under dir.
func fakeInstall(t *testing.T, dir, productInfo string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "inspect.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "product-info.json"), []byte(productInfo), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

const phpstormInfo = `{
  "name": "PhpStorm", "version": "2026.2.1", "productCode": "PS",
  "dataDirectoryName": "PhpStorm2026.2", "envVarBaseName": "PHPSTORM",
  "launch": [{"os": "Linux", "launcherPath": "bin/phpstorm"}]
}`

const golandNoEnvBase = `{
  "name": "GoLand", "version": "2026.1.1", "productCode": "GO",
  "dataDirectoryName": "GoLand2026.1",
  "launch": [{"os": "Linux", "launcherPath": "bin/goland"}]
}`

// Old releases named the launcher with a .sh extension.
const golandOldLauncher = `{
  "name": "GoLand", "version": "2021.1", "productCode": "GO",
  "dataDirectoryName": "GoLand2021.1",
  "launch": [{"os": "Linux", "launcherPath": "bin/goland.sh"}]
}`

func TestLoad(t *testing.T) {
	home := fakeInstall(t, filepath.Join(t.TempDir(), "phpstorm"), phpstormInfo)
	got, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	want := IDE{Home: home, Name: "PhpStorm", Version: "2026.2.1", ProductCode: "PS",
		DataDir: "PhpStorm2026.2", EnvVarBase: "PHPSTORM"}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestLoadEnvVarBaseFallback(t *testing.T) {
	for name, info := range map[string]string{"plain": golandNoEnvBase, "old .sh": golandOldLauncher} {
		home := fakeInstall(t, filepath.Join(t.TempDir(), "goland"), info)
		got, err := Load(home)
		if err != nil {
			t.Fatal(err)
		}
		if got.EnvVarBase != "GOLAND" {
			t.Errorf("%s launcher: EnvVarBase = %q, want GOLAND (from launcherPath)", name, got.EnvVarBase)
		}
	}
}

func TestLoadRejectsWithoutInspect(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "product-info.json"), []byte(phpstormInfo), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Error("Load succeeded without bin/inspect.sh")
	}
}

// A directory carries 0755 like any executable does, so the mode bits alone
// once let one named bin/inspect.sh pass for the launcher — and every
// directory holding one look like an IDE to Discover.
func TestLoadRejectsInspectDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin", "inspect.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "product-info.json"), []byte(phpstormInfo), 0o644); err != nil {
		t.Fatal(err)
	}
	if it, err := Load(dir); err == nil {
		t.Errorf("Load accepted a directory named bin/inspect.sh: %+v", it)
	}
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	fakeInstall(t, filepath.Join(root, "phpstorm"), phpstormInfo)
	fakeInstall(t, filepath.Join(root, "goland"), golandNoEnvBase)
	if err := os.MkdirAll(filepath.Join(root, "not-an-ide"), 0o755); err != nil {
		t.Fatal(err)
	}
	ides := Discover([]string{filepath.Join(root, "*")})
	if len(ides) != 2 {
		t.Fatalf("found %d IDEs, want 2: %+v", len(ides), ides)
	}
}

// A Toolbox-style install is both phpstorm and phpstorm-2026.2; listing it
// twice would put the same IDE in --list-ides twice and let Guess pick between
// two spellings of one path.
func TestDiscoverSymlink(t *testing.T) {
	root := t.TempDir()
	fakeInstall(t, filepath.Join(root, "phpstorm-2026.2"), phpstormInfo)
	link := filepath.Join(root, "phpstorm")
	if err := os.Symlink(filepath.Join(root, "phpstorm-2026.2"), link); err != nil {
		t.Fatal(err)
	}
	ides := Discover([]string{filepath.Join(root, "*")})
	if len(ides) != 1 {
		t.Fatalf("found %d IDEs, want 1: %+v", len(ides), ides)
	}
	// Lexical glob order puts the symlink first, and it is the stable path.
	if ides[0].Home != link {
		t.Errorf("Home = %q, want the symlink %q", ides[0].Home, link)
	}
}

// The seen set spans every pattern, not one at a time: /opt/* and ~/opt/*
// reaching the same directory is one installation.
func TestDiscoverOverlappingGlobs(t *testing.T) {
	root := t.TempDir()
	fakeInstall(t, filepath.Join(root, "goland"), golandNoEnvBase)
	ides := Discover([]string{filepath.Join(root, "*"), filepath.Join(root, "goland")})
	if len(ides) != 1 {
		t.Fatalf("found %d IDEs, want 1: %+v", len(ides), ides)
	}
}

// XDG_DATA_HOME moves Toolbox's apps directory; a relative value is ignored,
// and no glob may ever come out relative to the current directory.
func TestDefaultGlobsDataHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	t.Setenv("XDG_DATA_HOME", "/data")
	globs := DefaultGlobs()
	if !slices.Contains(globs, filepath.Join("/data", "JetBrains", "Toolbox", "apps", "*")) {
		t.Errorf("XDG_DATA_HOME=/data not honored: %v", globs)
	}
	if slices.Contains(globs, filepath.Join(home, ".local", "share", "JetBrains", "Toolbox", "apps", "*")) {
		t.Errorf("the $HOME variant survived XDG_DATA_HOME=/data: %v", globs)
	}

	t.Setenv("XDG_DATA_HOME", "relative/data")
	fallback := DefaultGlobs()
	if !slices.Contains(fallback, filepath.Join(home, ".local", "share", "JetBrains", "Toolbox", "apps", "*")) {
		t.Errorf("a relative XDG_DATA_HOME did not fall back to $HOME: %v", fallback)
	}

	for _, gs := range [][]string{globs, fallback} {
		for _, g := range gs {
			if !filepath.IsAbs(g) {
				t.Errorf("glob %q is relative to the current directory", g)
			}
		}
	}
}

// A '[' in $HOME is a character class to filepath.Glob, which then matches
// nothing and says nothing about it: the two home-relative patterns silently
// found no installation at all until the prefix was escaped.
func TestDefaultGlobsHomeWithMetacharacters(t *testing.T) {
	home := filepath.Join(t.TempDir(), "pat[1]*?")
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "") // unset: DataHome falls back under $HOME too
	toolbox := filepath.Join(home, ".local", "share", "JetBrains", "Toolbox", "apps")
	if err := os.MkdirAll(toolbox, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeInstall(t, filepath.Join(toolbox, "phpstorm"), phpstormInfo)
	fakeInstall(t, filepath.Join(home, "opt", "goland"), golandNoEnvBase)

	// Only the spliced patterns are under test; /opt and /usr/share belong to
	// whatever machine this runs on and would make the count a lottery.
	var globs []string
	for _, g := range DefaultGlobs() {
		if strings.HasPrefix(g, escapeGlob(home)) {
			globs = append(globs, g)
		}
	}
	if len(globs) != 2 {
		t.Fatalf("%d globs under the home directory, want 2: %q", len(globs), globs)
	}
	if ides := Discover(globs); len(ides) != 2 {
		t.Errorf("Discover found %d IDEs under a home spelled %q, want 2: %+v", len(ides), home, ides)
	}
}

func TestGuess(t *testing.T) {
	ps := IDE{ProductCode: "PS"}
	gogo := IDE{ProductCode: "GO"}
	iu := IDE{ProductCode: "IU"}
	pc := IDE{ProductCode: "PC"}
	ws := IDE{ProductCode: "WS"}
	cl := IDE{ProductCode: "CL"}
	rr := IDE{ProductCode: "RR"}

	project := func(files ...string) string {
		dir := t.TempDir()
		for _, f := range files {
			if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	tests := []struct {
		name     string
		files    []string
		ides     []IDE
		want     string // product code, "" when Guess must refuse
		wantNote string
	}{
		{name: "go project", files: []string{"go.mod"}, ides: []IDE{ps, gogo}, want: "GO"},
		{name: "php project", files: []string{"composer.json", "package.json"}, ides: []IDE{ws, ps}, want: "PS"},
		{name: "edition twin counts", files: []string{"pyproject.toml"}, ides: []IDE{pc}, want: "PC"},
		{name: "idea substitutes for goland", files: []string{"go.mod"}, ides: []IDE{ps, iu},
			want: "IU", wantNote: "substituting for GoLand"},
		{name: "package.json takes any commercial ide", files: []string{"package.json"}, ides: []IDE{ps},
			want: "PS", wantNote: "substituting for WebStorm"},
		// A build manifest outranks the Python markers that so often sit beside
		// it without a line of Python behind them.
		{name: "pom.xml outranks a docs requirements.txt", files: []string{"pom.xml", "requirements.txt"},
			ides: []IDE{iu, pc}, want: "IU"},
		{name: "cmake outranks pyproject", files: []string{"CMakeLists.txt", "pyproject.toml"},
			ides: []IDE{cl, pc}, want: "CL", wantNote: "CMakeLists.txt over pyproject.toml (PyCharm)"},
		{name: "a lost marker earns a note", files: []string{"go.mod", "composer.json"},
			ides: []IDE{gogo, ps}, want: "GO", wantNote: "go.mod over composer.json (PhpStorm)"},
		{name: "every lost marker is named", files: []string{"Cargo.toml", "CMakeLists.txt", "pyproject.toml"},
			ides: []IDE{rr}, want: "RR", wantNote: "Cargo.toml over CMakeLists.txt (CLion), pyproject.toml (PyCharm)"},
		// GoLand analyzes JS, and IDEA analyzes Python: nothing was lost, so
		// nothing is said.
		{name: "a marker the winner covers is no loss", files: []string{"go.mod", "package.json"}, ides: []IDE{gogo}, want: "GO"},
		{name: "substitution and a lost marker", files: []string{"go.mod", "CMakeLists.txt"}, ides: []IDE{iu},
			want: "IU", wantNote: "substituting for GoLand; go.mod over CMakeLists.txt (CLion)"},
		{name: "no marker falls back to idea", ides: []IDE{ps, iu}, want: "IU", wantNote: "no marker file matched"},
		{name: "no marker, one install", ides: []IDE{ps}, want: "PS", wantNote: "no marker file matched; the only install"},
		{name: "no marker, two installs", ides: []IDE{ws, ps}},
		{name: "product not installed", files: []string{"pyproject.toml"}, ides: []IDE{gogo, ps}},
		{name: "idea is no rust substitute", files: []string{"Cargo.toml"}, ides: []IDE{iu}},
		{name: "nothing installed", files: []string{"go.mod"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, note, err := Guess(project(tt.files...), tt.ides)
			if tt.want == "" {
				if err == nil {
					t.Fatalf("Guess = %q, want an error", got.ProductCode)
				}
				var u *Unavailable
				if !errors.As(err, &u) {
					t.Fatalf("error is %T, want *Unavailable", err)
				}
				if len(u.Have) != len(tt.ides) {
					t.Errorf("Have has %d IDEs, want %d", len(u.Have), len(tt.ides))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.ProductCode != tt.want || note != tt.wantNote {
				t.Errorf("Guess = %q, %q; want %q, %q", got.ProductCode, note, tt.want, tt.wantNote)
			}
		})
	}
}

// The reported bug: a marker matches, its product is missing, and an unrelated
// IDE used to run and report almost nothing.
func TestGuessNamesTheMissingProduct(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := Guess(dir, []IDE{{ProductCode: "GO"}, {ProductCode: "PS"}})
	var u *Unavailable
	if !errors.As(err, &u) {
		t.Fatalf("error is %v (%T), want *Unavailable", err, err)
	}
	if u.Marker != "pyproject.toml" || u.Product != "PyCharm" || len(u.Have) != 2 {
		t.Errorf("got %+v, want pyproject.toml/PyCharm with 2 installs", u)
	}
	if want := "pyproject.toml makes this a PyCharm project; no PyCharm installation was found"; u.Error() != want {
		t.Errorf("Error() = %q, want %q", u.Error(), want)
	}
	if got := (&Unavailable{}).Error(); got != "no IDE installation found" {
		t.Errorf("nothing installed: Error() = %q", got)
	}
}

// The deciding marker is the only one that can name a product: a Maven
// repository carrying a docs requirements.txt asks for IDEA even where PyCharm
// is the one installed, rather than quietly running PyCharm over Java sources
// it cannot read and calling the result clean.
func TestGuessRefusesRatherThanFallsThrough(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"pom.xml", "requirements.txt"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, _, err := Guess(dir, []IDE{{ProductCode: "PY"}})
	var u *Unavailable
	if !errors.As(err, &u) {
		t.Fatalf("Guess = %q, %v; want an *Unavailable", got.ProductCode, err)
	}
	if u.Marker != "pom.xml" || u.Product != "IntelliJ IDEA" {
		t.Errorf("got %+v, want pom.xml/IntelliJ IDEA", u)
	}
}

// *.sln and *.gemspec cannot be matched by name.
func TestGuessPatternMarkers(t *testing.T) {
	for file, product := range map[string]string{"app.sln": "Rider", "x.gemspec": "RubyMine"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		_, _, err := Guess(dir, []IDE{{ProductCode: "GO"}})
		var u *Unavailable
		if !errors.As(err, &u) || u.Product != product || u.Marker != file {
			t.Errorf("Guess(%s) = %v, want an Unavailable naming %s", file, err, product)
		}
	}
}

func TestFindRoot(t *testing.T) {
	// FindRoot canonicalizes what it returns, so the fixture root has to be
	// canonical too: t.TempDir() sits behind a symlink on macOS (/var) and
	// under any symlinked TMPDIR.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{".idea", "app/modules/acme_api"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	gotRoot, gotSub, err := FindRoot(filepath.Join(root, "app/modules/acme_api"))
	if err != nil {
		t.Fatal(err)
	}
	if gotRoot != root || gotSub != filepath.Join("app", "modules", "acme_api") {
		t.Errorf("got (%q, %q), want (%q, %q)", gotRoot, gotSub, root, "app/modules/acme_api")
	}

	gotRoot, gotSub, err = FindRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if gotRoot != root || gotSub != "" {
		t.Errorf("at root: got (%q, %q), want (%q, \"\")", gotRoot, gotSub, root)
	}
}

// A symlinked cwd must resolve to the real root, or $PROJECT_DIR$-relative
// paths in the results stop matching every ignore rule.
func TestFindRootSymlink(t *testing.T) {
	target := t.TempDir()
	for _, d := range []string{".idea", "sub"} {
		if err := os.MkdirAll(filepath.Join(target, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	gotRoot, gotSub, err := FindRoot(filepath.Join(link, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	if gotRoot != want || gotSub != "sub" {
		t.Errorf("got (%q, %q), want (%q, \"sub\")", gotRoot, gotSub, want)
	}
}
