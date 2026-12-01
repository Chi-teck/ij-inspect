package run

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Chi-teck/ij-inspect/internal/ide"
	"github.com/Chi-teck/ij-inspect/internal/sandbox"
)

func TestResultsDir(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/cache")
	const proj = "/cache/ij-inspect/results/acme-836b354f/"
	tests := []struct{ root, sub, want string }{
		{"/home/x/acme", "", proj + "all-e3b0c442"},
		{"/home/x/acme", "app/modules/acme_api", proj + "app+modules+acme_api-d301bbb2"},
		{"/home/x/acme", "services/foo", proj + "services+foo-f5098f84"},
		{"/home/x/acme", "all", proj + "all-5ef5ef03"},
	}
	for _, tt := range tests {
		got, err := ResultsDir(tt.root, tt.sub)
		if err != nil || got != tt.want {
			t.Errorf("ResultsDir(%q, %q) = %q, %v; want %q", tt.root, tt.sub, got, err, tt.want)
		}
	}
}

// Slots that look alike must not be alike: a collision would render one
// project's or scope's findings for another, and the next real run would wipe
// the neighbor's cache.
func TestResultsDirCollisions(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/cache")
	pairs := [][2][2]string{
		{{"/home/x/acme", ""}, {"/home/y/acme", ""}},       // same basename, different checkouts
		{{"/home/x/acme", "a/b"}, {"/home/x/acme", "a+b"}}, // separator mangling
		{{"/home/x/acme", ""}, {"/home/x/acme", "all"}},    // whole project vs a directory named all
		{{"/home/x/acme", "a/b+c"}, {"/home/x/acme", "a+b/c"}},
	}
	for _, p := range pairs {
		a, errA := ResultsDir(p[0][0], p[0][1])
		b, errB := ResultsDir(p[1][0], p[1][1])
		if errA != nil || errB != nil {
			t.Fatalf("ResultsDir errors: %v, %v", errA, errB)
		}
		if a == b {
			t.Errorf("ResultsDir%v and ResultsDir%v share %q", p[0], p[1], a)
		}
	}
}

// profileXML is what the IDE writes for a profile: the file name is mangled
// from the profile's own name, which only the myName option spells in full.
func profileXML(name string) string {
	return `<component name="InspectionProjectProfileManager">
  <profile version="1.0">
    <option name="myName" value="` + name + `" />
  </profile>
</component>
`
}

// settingsXML is what the IDE writes once a profile has been picked. use is
// USE_PROJECT_PROFILE: false is what switching the project to one of the IDE's
// global profiles leaves behind, PROJECT_PROFILE still naming the project
// profile picked before it and no longer applied.
func settingsXML(name string, use bool) string {
	return `<component name="InspectionProjectProfileManager">
  <settings>
    <option name="PROJECT_PROFILE" value="` + name + `" />
    <option name="USE_PROJECT_PROFILE" value="` + strconv.FormatBool(use) + `" />
    <version value="1.0" />
  </settings>
</component>
`
}

// project writes an .idea/inspectionProfiles directory, files given as
// name → contents, and returns the root.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, ".idea", "inspectionProfiles")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestProfileCommitted(t *testing.T) {
	root := project(t, map[string]string{"Project_Default.xml": profileXML("Project Default")})
	got, note, err := Profile(root, t.TempDir())
	want := filepath.Join(root, ".idea", "inspectionProfiles", "Project_Default.xml")
	if err != nil || got != want || note != "" {
		t.Errorf("Profile = %q, %q, %v; want %q and no note", got, note, err, want)
	}
}

// A team profile selected in profiles_settings.xml is what the open IDE
// inspects with; replacing it with Project_Default.xml would report a
// different set of findings from the one the developer sees.
func TestProfileSelected(t *testing.T) {
	root := project(t, map[string]string{
		"profiles_settings.xml": settingsXML("Team Strict", true),
		"Project_Default.xml":   profileXML("Project Default"),
		"Team_Strict.xml":       profileXML("Team Strict"),
	})
	got, note, err := Profile(root, t.TempDir())
	want := filepath.Join(root, ".idea", "inspectionProfiles", "Team_Strict.xml")
	if err != nil || got != want || note != "" {
		t.Errorf("Profile = %q, %q, %v; want %q and no note", got, note, err, want)
	}
}

// The file name is the IDE's mangling of the profile name, so the match is on
// the name inside the file — here a profile whose name survives no mangling.
func TestProfileSelectedByNameNotFileName(t *testing.T) {
	root := project(t, map[string]string{
		"profiles_settings.xml": settingsXML("Strict (CI)", true),
		"Strict__CI_.xml":       profileXML("Strict (CI)"),
	})
	got, note, err := Profile(root, t.TempDir())
	want := filepath.Join(root, ".idea", "inspectionProfiles", "Strict__CI_.xml")
	if err != nil || got != want || note != "" {
		t.Errorf("Profile = %q, %q, %v; want %q and no note", got, note, err, want)
	}
}

// A selection nothing defines is a silent switch of profiles: say so.
func TestProfileSelectedMissing(t *testing.T) {
	root := project(t, map[string]string{
		"profiles_settings.xml": settingsXML("Team Strict", true),
		"Project_Default.xml":   profileXML("Project Default"),
	})
	got, note, err := Profile(root, t.TempDir())
	want := filepath.Join(root, ".idea", "inspectionProfiles", "Project_Default.xml")
	if err != nil || got != want {
		t.Fatalf("Profile = %q, %v; want %q", got, err, want)
	}
	if !strings.Contains(note, `"Team Strict"`) || !strings.Contains(note, "Project_Default.xml") {
		t.Errorf("note = %q; want the selection and the fallback named", note)
	}
}

// USE_PROJECT_PROFILE off is the project sent to one of the IDE's global
// profiles, and the IDE leaves PROJECT_PROFILE naming the project profile that
// was in force before. Inspecting with that file is the divergence the switch
// was thrown to end — and the quietest kind, since the file it names is right
// there to be found.
func TestProfileGlobal(t *testing.T) {
	root := project(t, map[string]string{
		"profiles_settings.xml": settingsXML("Team Strict", false),
		"Project_Default.xml":   profileXML("Project Default"),
		"Team_Strict.xml":       profileXML("Team Strict"),
	})
	got, note, err := Profile(root, t.TempDir())
	want := filepath.Join(root, ".idea", "inspectionProfiles", "Project_Default.xml")
	if err != nil || got != want {
		t.Fatalf("Profile = %q, %v; want %q", got, err, want)
	}
	if !strings.Contains(note, "USE_PROJECT_PROFILE") || !strings.Contains(note, "Project_Default.xml") {
		t.Errorf("note = %q; want the switch and the fallback named", note)
	}
}

// Same switch with nothing to fall back on: the note must still be about the
// switch, not about profiles nobody selected — that reading blames the project
// files for a setting that overrode them.
func TestProfileGlobalWithoutDefault(t *testing.T) {
	root := project(t, map[string]string{
		"profiles_settings.xml": settingsXML("Team Strict", false),
		"Team_Strict.xml":       profileXML("Team Strict"),
	})
	sb := t.TempDir()
	got, note, err := Profile(root, sb)
	if err != nil || got != filepath.Join(sb, "Default.xml") {
		t.Fatalf("Profile = %q, %v", got, err)
	}
	if !strings.Contains(note, "USE_PROJECT_PROFILE") || strings.Contains(note, "nothing selects") {
		t.Errorf("note = %q; want the switch named, not an unselected-profiles note", note)
	}
}

// Profiles nobody selects are worth a line too: none of them is being applied.
func TestProfileUnselected(t *testing.T) {
	root := project(t, map[string]string{"Team_Strict.xml": profileXML("Team Strict")})
	sb := t.TempDir()
	got, note, err := Profile(root, sb)
	if err != nil || got != filepath.Join(sb, "Default.xml") {
		t.Fatalf("Profile = %q, %v", got, err)
	}
	if !strings.Contains(note, "Team_Strict.xml") {
		t.Errorf("note = %q; want the unselected profile named", note)
	}
}

// A settings file the IDE cannot have written must not stop a run that
// Project_Default.xml can still serve — but it must not pass for a project that
// selects nothing either: whatever profile the IDE applies is in there, and the
// run is not using it.
func TestProfileBrokenSettings(t *testing.T) {
	root := project(t, map[string]string{
		"profiles_settings.xml": "<component",
		"Project_Default.xml":   profileXML("Project Default"),
	})
	got, note, err := Profile(root, t.TempDir())
	want := filepath.Join(root, ".idea", "inspectionProfiles", "Project_Default.xml")
	if err != nil || got != want {
		t.Fatalf("Profile = %q, %v; want %q", got, err, want)
	}
	if !strings.Contains(note, "profiles_settings.xml") || !strings.Contains(note, "Project_Default.xml") {
		t.Errorf("note = %q; want the unreadable file and the fallback named", note)
	}
}

// A settings file that is there and cannot be opened is not a missing one: the
// selection is unknown, not empty, and the note has to say so, or it sends the
// reader looking for a profile nobody failed to select.
func TestProfileUnreadableSettings(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode 0 file regardless")
	}
	root := project(t, map[string]string{
		"profiles_settings.xml": settingsXML("Team Strict", true),
		"Project_Default.xml":   profileXML("Project Default"),
	})
	settings := filepath.Join(root, ".idea", "inspectionProfiles", "profiles_settings.xml")
	if err := os.Chmod(settings, 0o000); err != nil {
		t.Fatal(err)
	}
	got, note, err := Profile(root, t.TempDir())
	want := filepath.Join(root, ".idea", "inspectionProfiles", "Project_Default.xml")
	if err != nil || got != want {
		t.Fatalf("Profile = %q, %v; want %q", got, err, want)
	}
	if !strings.Contains(note, "profiles_settings.xml") || strings.Contains(note, "nothing selects") {
		t.Errorf("note = %q; want the unreadable file named, not an unselected-profiles note", note)
	}
}

func TestProfileFallback(t *testing.T) {
	sb := t.TempDir()
	got, note, err := Profile(t.TempDir(), sb)
	if err != nil || got != filepath.Join(sb, "Default.xml") || note != "" {
		t.Fatalf("Profile = %q, %q, %v", got, note, err)
	}
	raw, _ := os.ReadFile(got)
	if !strings.Contains(string(raw), `value="Default"`) {
		t.Errorf("fallback profile content: %s", raw)
	}
}

// fakeIDE builds an installation whose inspect.sh records its args and env,
// then writes into the output dir (or not, per script).
func fakeIDE(t *testing.T, script string) ide.IDE {
	t.Helper()
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "bin"), 0o755)
	os.WriteFile(filepath.Join(home, "product-info.json"), []byte(
		`{"name":"Fake","version":"1.0","productCode":"FK","dataDirectoryName":"Fake1.0","envVarBaseName":"FAKE"}`), 0o644)
	os.WriteFile(filepath.Join(home, "bin", "inspect.sh"), []byte(script), 0o755)
	it, err := ide.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func TestInspect(t *testing.T) {
	it := fakeIDE(t, "#!/bin/sh\necho \"$@\" > \"$3/args.txt\"\necho \"$FAKE_PROPERTIES\" >> \"$3/args.txt\"\n")
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	os.MkdirAll(out, 0o755)
	os.WriteFile(filepath.Join(out, "stale.json"), []byte("old"), 0o644) // must be replaced
	j := Job{
		IDE: it, Sandbox: sandbox.Sandbox{Properties: "/sb/idea.properties"},
		Root: "/proj", Sub: "app/sub", Profile: "/prof.xml", Out: out,
	}
	if err := Inspect(j, 0, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "stale.json")); !os.IsNotExist(err) {
		t.Error("stale result survived the run")
	}
	raw, _ := os.ReadFile(filepath.Join(out, "args.txt"))
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	args := strings.Fields(lines[0])
	if len(lines) != 2 || len(args) != 8 {
		t.Fatalf("inspect.sh recorded:\n%s", raw)
	}
	// The output path the IDE is given is a staging directory beside the
	// results, never the results directory itself: what it fills in as it goes
	// is not what --cache may find where the finished results live.
	if wrote := args[2]; wrote == out || filepath.Dir(filepath.Dir(wrote)) != dir {
		t.Errorf("inspect.sh wrote to %q; want a staging directory beside %q", wrote, out)
	}
	args[2] = "<out>"
	got := strings.Join(args, " ") + "\n" + lines[1]
	want := "/proj /prof.xml <out> -format json -v1 -d /proj/app/sub\n/sb/idea.properties"
	if got != want {
		t.Errorf("inspect.sh saw:\n%s\nwant:\n%s", got, want)
	}
	if !HasOutput(out) {
		t.Error("a finished run left no marker behind")
	}
	// The staging directory is the run's own business and must not outlive it.
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("beside the results: %v, %v; want the results directory alone", entries, err)
	}
}

// A run that dies — an OOM, a project that fails to open, a Ctrl-C — must leave
// the last finished run where --cache can still render it. Emptying the results
// directory before starting is what used to make every failed run destroy the
// results of the one before it, so the instant-reconfigure workflow --cache is
// sold on needed a full IDE run to get back.
func TestInspectFailureKeepsPreviousResults(t *testing.T) {
	dir := t.TempDir()
	j := Job{
		IDE:  fakeIDE(t, "#!/bin/sh\necho finished > \"$3/PhpUnused.json\"\n"),
		Out:  filepath.Join(dir, "out"),
		Root: "/p", Profile: "/x",
	}
	if err := Inspect(j, 0, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	j.IDE = fakeIDE(t, "#!/bin/sh\necho half > \"$3/PhpUnused.json\"\nexit 137\n")
	if err := Inspect(j, 0, &strings.Builder{}); err == nil {
		t.Fatal("killed IDE reported as a successful run")
	}
	if !HasOutput(j.Out) {
		t.Fatal("a failed run took the results of the finished one before it")
	}
	raw, err := os.ReadFile(filepath.Join(j.Out, "PhpUnused.json"))
	if err != nil || strings.TrimSpace(string(raw)) != "finished" {
		t.Errorf("results after the failed run = %q, %v; want the finished run's", raw, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("beside the results: %v, %v; want the results directory alone", entries, err)
	}
}

func TestInspectEmptyOutput(t *testing.T) {
	it := fakeIDE(t, "#!/bin/sh\nexit 0\n")
	j := Job{IDE: it, Out: filepath.Join(t.TempDir(), "out"), Root: "/p", Profile: "/x"}
	err := Inspect(j, 0, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "wrote nothing") {
		t.Errorf("want empty-output error, got %v", err)
	}
}

// A scope with nothing wrong in it leaves only .descriptions.json behind. That
// is a clean run and must not be mistaken for one that failed.
func TestInspectCleanScope(t *testing.T) {
	it := fakeIDE(t, "#!/bin/sh\necho '{}' > \"$3/.descriptions.json\"\n")
	var progress strings.Builder
	j := Job{IDE: it, Out: filepath.Join(t.TempDir(), "out"), Root: "/p", Profile: "/x"}
	if err := Inspect(j, 0, &progress); err != nil {
		t.Errorf("clean scope reported as a failed run: %v", err)
	}
	if progress.String() != "" {
		t.Errorf("clean scope dumped the IDE's output: %q", progress.String())
	}
	if !HasOutput(j.Out) {
		t.Error("clean scope not offered to --cache")
	}
}

// What a killed IDE left in the directory is not a result: --cache must refuse
// it rather than render half a run — or, when only .descriptions.json got
// written, replay a crash as a clean project forever.
func TestInspectFailureLeavesNothingToCache(t *testing.T) {
	it := fakeIDE(t, "#!/bin/sh\necho '{}' > \"$3/.descriptions.json\"\nexit 137\n")
	j := Job{IDE: it, Out: filepath.Join(t.TempDir(), "out"), Root: "/p", Profile: "/x"}
	if err := Inspect(j, 0, &strings.Builder{}); err == nil {
		t.Fatal("killed IDE reported as a successful run")
	}
	if HasOutput(j.Out) {
		t.Error("--cache would render what a killed IDE left behind")
	}
}

// An unusable env var base means inspect.sh would never see the sandbox
// properties and would touch the live IDE's settings — the run must refuse.
func TestInspectRefusesBadEnvVarBase(t *testing.T) {
	it := fakeIDE(t, "#!/bin/sh\ntouch \"$3/x.json\"\n")
	it.EnvVarBase = ""
	j := Job{IDE: it, Out: filepath.Join(t.TempDir(), "out"), Root: "/p", Profile: "/x"}
	err := Inspect(j, 0, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "envVarBaseName") {
		t.Errorf("want envVarBaseName guard error, got %v", err)
	}
}

// The IDE leaves processes behind that inherited its output — fsnotifier, an
// external quality tool — and below -vv that output is a pipe os/exec made for
// a buffer, which Wait cannot stop reading while any of them holds it open. A
// finished inspection then hangs for as long as that process happens to live,
// and the results it did write never arrive. The script's background sleep
// outlasts the whole test suite, so anything but the delay expiring shows up as
// a test that takes ten seconds rather than one that hangs.
func TestInspectOutlivingChild(t *testing.T) {
	prev := waitDelay
	waitDelay = 100 * time.Millisecond
	t.Cleanup(func() { waitDelay = prev })

	it := fakeIDE(t, "#!/bin/sh\nsleep 10 &\necho '{}' > \"$3/.descriptions.json\"\n")
	var progress strings.Builder
	j := Job{IDE: it, Out: filepath.Join(t.TempDir(), "out"), Root: "/p", Profile: "/x"}
	start := time.Now()
	err := Inspect(j, 0, &progress)
	if waited := time.Since(start); waited > 5*time.Second {
		t.Errorf("Inspect waited %v for a process the IDE left behind", waited)
	}
	// The process that lingered had nothing to do with the inspection, which
	// finished: calling that a failed run costs the caller a whole set of
	// results and exit 3 for it.
	if err != nil {
		t.Fatalf("finished run reported as a failure: %v", err)
	}
	if !HasOutput(j.Out) {
		t.Error("results of a finished run never reached their directory")
	}
	if !strings.Contains(progress.String(), "still holds its output") {
		t.Errorf("nothing said about the wait: %q", progress.String())
	}
}

func TestInspectFailure(t *testing.T) {
	it := fakeIDE(t, "#!/bin/sh\necho boom >&2\nexit 7\n")
	var progress strings.Builder
	j := Job{IDE: it, Out: filepath.Join(t.TempDir(), "out"), Root: "/p", Profile: "/x"}
	err := Inspect(j, 0, &progress)
	if err == nil || !strings.Contains(err.Error(), "exit status 7") {
		t.Errorf("want exit failure, got %v", err)
	}
	if !strings.Contains(progress.String(), "boom") {
		t.Errorf("kept IDE output not shown on failure: %q", progress.String())
	}
}

// Ctrl-C used to end this process on the spot: the sandbox lock went with it
// while the IDE was still shutting down, and the staging directory stayed
// behind. The signal goes to this process alone, as `kill -INT` would send it,
// so the fake IDE hears of it only if Inspect passes it on.
func TestInspectInterrupted(t *testing.T) {
	marks := t.TempDir()
	started, told := filepath.Join(marks, "started"), filepath.Join(marks, "told")
	it := fakeIDE(t, "#!/bin/sh\ntrap 'touch \""+told+"\"; exit 130' INT\ntouch \""+started+"\"\nwhile :; do sleep 0.05; done\n")
	dir := t.TempDir()
	j := Job{IDE: it, Out: filepath.Join(dir, "out"), Root: "/p", Profile: "/x"}
	done := make(chan error, 1)
	go func() { done <- Inspect(j, 0, &strings.Builder{}) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake IDE never started")
		}
	}
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || err.Error() != "interrupted" {
			t.Errorf("want the run reported as interrupted, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Inspect still waiting 10s after the interrupt")
	}
	if _, err := os.Stat(told); err != nil {
		t.Error("the interrupt was not passed on to the IDE")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("beside the results: %v, %v; want nothing — no results, no staging directory", entries, err)
	}
}
