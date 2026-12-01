// Package run launches an IDE's inspect subcommand headlessly against the
// prepared sandbox.
package run

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Chi-teck/ij-inspect/internal/ide"
	"github.com/Chi-teck/ij-inspect/internal/sandbox"
)

// slot names a cache directory after label but settles identity with a short
// digest of key, which the label alone cannot: two checkouts both named acme,
// or the scope a/b and a subdirectory literally named a+b, would otherwise
// share a slot and one would silently be reported as the other. The label is
// kept only so the cache stays readable. Renamed slots just regenerate.
func slot(label, key string) string {
	sum := sha256.Sum256([]byte(key))
	return label + "-" + hex.EncodeToString(sum[:4])
}

// ResultsDir is where inspect output lands for a project/scope pair. Outside
// the project tree on purpose: results are bulky, regenerated often, and would
// sooner or later get committed by accident.
func ResultsDir(root, sub string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	// The whole sub path, not its basename: services/foo and packages/foo must
	// not share a slot.
	scope := "all"
	if sub != "" {
		scope = strings.ReplaceAll(sub, "/", "+")
	}
	return filepath.Join(cache, "ij-inspect", "results", slot(filepath.Base(root), root), slot(scope, sub)), nil
}

// An essentially empty profile means "every inspection at its default setting".
const emptyProfile = `<component name="InspectionProjectProfileManager">
  <profile version="1.0">
    <option name="myName" value="Default" />
  </profile>
</component>
`

// Where a project keeps its inspection profiles. One file per profile, plus
// profiles_settings.xml naming the one in force; Project_Default.xml is what
// the IDE writes for a project nobody switched away from it.
const (
	settingsFile   = "profiles_settings.xml"
	defaultProfile = "Project_Default.xml"
)

var profileDir = filepath.Join(".idea", "inspectionProfiles")

// option is how both files spell every value they hold:
//
//	<option name="PROJECT_PROFILE" value="Team Strict" />
type option struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

func value(opts []option, name string) string {
	for _, o := range opts {
		if o.Name == name {
			return o.Value
		}
	}
	return ""
}

// selection is what profiles_settings.xml has to say about the profile in
// force. The three fields are three different answers: this project profile,
// none of the project's, cannot tell. Collapsing them into one profile name is
// how a run comes to inspect with something other than what the open IDE
// applies, without anyone being told.
type selection struct {
	name   string // PROJECT_PROFILE: the project profile last picked
	global bool   // USE_PROJECT_PROFILE="false": name is not the one in force
	err    error  // the file is there and could not be read
}

// selected reads profiles_settings.xml. A missing file is the ordinary shape —
// the IDE writes one only once somebody picks a profile — and selects nothing.
//
// A file that is there and cannot be read or parsed is kept as an error rather
// than answered with the same empty selection: it hides whichever profile the
// IDE applies, so the run diverges without knowing from what, and saying
// "nothing selects a profile" would send the reader looking anywhere but at the
// file that is actually broken. It is still not a hard error — it must not stop
// a run that the Project_Default.xml beside it can serve.
//
// USE_PROJECT_PROFILE is the switch between the project's own profiles and the
// IDE's global ones, and turning it off leaves PROJECT_PROFILE behind naming
// the project profile last picked. Reading that name alone therefore inspects
// with a profile the IDE has been told to stop using. A file that leaves the
// option out — a handwritten one, or one from before the IDE wrote it — means
// the project's own profiles, which is what the IDE defaults to, so only an
// explicit "false" counts.
func selected(dir string) selection {
	path := filepath.Join(dir, settingsFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return selection{}
		}
		return selection{err: err}
	}
	var s struct {
		Settings struct {
			Options []option `xml:"option"`
		} `xml:"settings"`
	}
	if err := xml.Unmarshal(raw, &s); err != nil {
		return selection{err: fmt.Errorf("%s: %v", path, err)}
	}
	return selection{
		name:   value(s.Settings.Options, "PROJECT_PROFILE"),
		global: value(s.Settings.Options, "USE_PROJECT_PROFILE") == "false",
	}
}

// profiles lists the profile files in dir, sorted, the settings file aside.
func profiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || n == settingsFile || !strings.HasSuffix(n, ".xml") {
			continue
		}
		names = append(names, n)
	}
	return names
}

// named finds the file defining the profile called name. The IDE derives the
// file name from the profile name and mangles whatever it cannot use — "Team
// Strict" is stored as Team_Strict.xml — so it is each candidate's own myName
// that decides, not its file name.
func named(dir string, files []string, name string) string {
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			continue
		}
		var p struct {
			Profile struct {
				Options []option `xml:"option"`
			} `xml:"profile"`
		}
		if err := xml.Unmarshal(raw, &p); err != nil {
			continue
		}
		if value(p.Profile.Options, "myName") == name {
			return filepath.Join(dir, f)
		}
	}
	return ""
}

// Profile returns the inspection profile the project is set to, or writes a
// minimal one into the sandbox for projects that have none. The second result
// is a note about a profile that was asked for and could not be used, empty
// when nothing was lost.
func Profile(root, sandboxDir string) (string, string, error) {
	dir := filepath.Join(root, profileDir)
	sel, files := selected(dir), profiles(dir)
	if sel.name != "" && !sel.global {
		if p := named(dir, files, sel.name); p != "" {
			return p, "", nil
		}
	}
	def := filepath.Join(dir, defaultProfile)
	if _, err := os.Stat(def); err == nil {
		return def, unresolved(sel, files, defaultProfile), nil
	}
	p := filepath.Join(sandboxDir, "Default.xml")
	if err := os.WriteFile(p, []byte(emptyProfile), 0o644); err != nil {
		return "", "", err
	}
	return p, unresolved(sel, files, "every inspection at its default setting"), nil
}

// unresolved explains a fallback nobody asked for: a settings file that cannot
// be read, a project sent to one of the IDE's global profiles, a selected
// profile whose file is nowhere in the directory, or profile files none of
// which is selected. Each way the run reports a different set of findings from
// the one the open IDE shows, which is worth a line. The cases are ordered by
// how much the earlier one invalidates: an unreadable file says nothing about
// what is selected, and a project on a global profile leaves PROJECT_PROFILE
// naming a profile that is no longer in force. Silent on the ordinary shapes —
// a Project_Default.xml with no profiles_settings.xml beside it, or no profiles
// at all.
func unresolved(sel selection, files []string, used string) string {
	switch {
	case sel.err != nil:
		return fmt.Sprintf("%v — cannot tell which inspection profile the project selects, inspecting with %s",
			sel.err, used)
	case sel.global:
		// The global profiles live in the IDE's own configuration, not in the
		// project, and nothing names which of them is current in a form this
		// run reads — so there is nothing to point inspect.sh at, only a
		// divergence to report.
		return fmt.Sprintf("%s turns USE_PROJECT_PROFILE off: the IDE inspects with one of its global profiles, which is not part of the project — inspecting with %s",
			settingsFile, used)
	case sel.name != "":
		return fmt.Sprintf("%s selects the %q inspection profile, but no file in %s defines it — inspecting with %s",
			settingsFile, sel.name, profileDir, used)
	case len(files) > 0 && !slices.Contains(files, defaultProfile):
		return fmt.Sprintf("%s holds %s, but nothing selects a profile — inspecting with %s",
			profileDir, strings.Join(files, ", "), used)
	}
	return ""
}

type Job struct {
	IDE     ide.IDE
	Sandbox sandbox.Sandbox
	Root    string // absolute project root
	Sub     string // scope below Root, "" for the whole project
	Profile string
	Out     string
}

// command builds the inspect invocation writing into out, which is the staging
// directory rather than j.Out for as long as the run may still fail. Every path
// must be absolute: with a relative project path the $PROJECT_DIR$ macros in
// .idea/*.xml resolve to nothing and external tools silently fail to launch.
func (j Job) command(out string) *exec.Cmd {
	args := []string{j.Root, j.Profile, out, "-format", "json", "-v1"}
	if j.Sub != "" {
		args = append(args, "-d", filepath.Join(j.Root, j.Sub))
	}
	cmd := exec.Command(filepath.Join(j.IDE.Home, "bin", "inspect.sh"), args...)
	cmd.Env = append(os.Environ(), j.IDE.EnvVarBase+"_PROPERTIES="+j.Sandbox.Properties)
	return cmd
}

// Results only ever enter their final directory by rename, never by being
// written or deleted in place. The IDE is pointed at a staging directory of
// this prefix — a sibling of the results directory, so the rename stays on one
// filesystem, uniquely named so that concurrent runs cannot write into each
// other's output. Emptying the results directory up front is what used to make
// a run that never finishes destroy the last one that did: the IDE dies on an
// OOM, a failed project open or a Ctrl-C, nothing takes the place of what was
// deleted, and --cache — the whole point of keeping results around — then has
// nothing to re-render until a full run is made again. A killed run can strand
// a staging directory; the next run leaves it be rather than risk deleting the
// staging directory of a run still going.
const stagePrefix = ".stage-"

// waitDelay bounds the wait for the IDE's output to reach its end once the IDE
// itself has exited. Below -vv the streams are a buffer rather than a file, so
// os/exec has to make a pipe and copy, and Wait cannot return until every write
// end of that pipe is closed — not just the IDE's. The IDE routinely leaves
// processes behind that inherited it: fsnotifier, and the external quality
// tools it starts for PHP_CodeSniffer, ESLint and their like. One of those
// outliving the JVM by a moment holds the pipe open. Wait then waits on a
// process this program never launched, cannot see and has no reason to wait
// for: the inspection is over and its files are already written. With no
// delay that wait has no end, so a finished run hangs the tool for as long as
// the stray process happens to live, which is the kind of failure that gets
// blamed on the IDE. At -vv the streams are the caller's own stderr, no pipe is
// made, and the identical run has always returned at once.
//
// The timer starts at the IDE's exit, not at the start of the run, so this
// bounds the tail alone: an inspection may legitimately take hours and nothing
// here shortens it. Five seconds is far longer than a healthy run's last few
// lines need and short enough not to read as a hang. A var only so the test
// covering this need not spend it.
var waitDelay = 5 * time.Second

// envVarName is what a launcher script accepts in <ENVVARBASE>_PROPERTIES.
var envVarName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// Inspect runs the IDE into a staging directory and renames the finished
// results over the previous ones. inspect.sh appends to the directory it is
// given, so that directory must start empty — results from an earlier run
// silently blend into this one otherwise.
// At verbosity ≥2 the IDE's own output streams to progress; below that it is
// kept only to show on failure, since the IDE prints nothing useful on success.
func Inspect(j Job, verbosity int, progress io.Writer) error {
	// A name inspect.sh never reads would silently bypass the sandbox and run
	// against the real IDE config — refuse instead.
	if !envVarName.MatchString(j.IDE.EnvVarBase) {
		return fmt.Errorf("%s: envVarBaseName %q is unusable — the sandbox would be ignored and the run would touch the live IDE's settings", j.IDE.Home, j.IDE.EnvVarBase)
	}
	// Left to its default, a Ctrl-C ends this process on the spot. The caller's
	// hold on the sandbox goes with it while the IDE, which got the same signal
	// from the terminal, is still shutting down, so a run started right after
	// meets "Only one instance of … can be run at a time". The deferred cleanups
	// never run either, and the staging directory below stays on disk. Caught
	// instead, the signal leaves this process waiting for the IDE to exit, and
	// everything after that unwinds as for any other failed run.
	//
	// Caught, not ignored: an ignored signal stays ignored across exec, so the
	// IDE would start deaf to Ctrl-C, while a caught one reverts to its default
	// in the child. Registered before anything below creates what a defer has
	// to clean up, and so released only after that cleanup has run.
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)
	if err := os.MkdirAll(filepath.Dir(j.Out), 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(j.Out), stagePrefix)
	if err != nil {
		return err
	}
	// Whatever happens below, the staging directory goes: failing to clear it
	// costs disk, not correctness, so its error is not worth reporting.
	defer func() { _ = os.RemoveAll(stage) }()
	// Created rather than left to inspect.sh, and with the mode the results
	// directory is meant to keep: MkdirTemp makes the stage itself 0700.
	out := filepath.Join(stage, "results")
	if err := os.Mkdir(out, 0o755); err != nil {
		return err
	}
	cmd := j.command(out)
	var kept bytes.Buffer
	if verbosity >= 2 {
		cmd.Stdout, cmd.Stderr = progress, progress
	} else {
		cmd.Stdout, cmd.Stderr = &kept, &kept
	}
	cmd.WaitDelay = waitDelay
	if verbosity >= 1 {
		fmt.Fprintf(progress, "exec     %s_PROPERTIES=%s %s\n", j.IDE.EnvVarBase, j.Sandbox.Properties, cmd)
	}
	// A signal sent to this process alone — kill -INT, a supervisor — never
	// reaches the IDE, which would then run to the end of an inspection nobody
	// is waiting for. So every one caught is passed on. When the terminal sent
	// it, the IDE gets it twice, and that costs nothing: the JVM answers SIGINT
	// by starting its shutdown, and a second request for the shutdown already
	// under way waits for it rather than starting another.
	interrupted := false
	if err = cmd.Start(); err == nil {
		waited := make(chan error, 1)
		go func() { waited <- cmd.Wait() }()
	wait:
		for {
			select {
			case <-interrupt:
				interrupted = true
				_ = cmd.Process.Signal(os.Interrupt)
			case err = <-waited:
				break wait
			}
		}
	}
	// Whatever the IDE managed before it stopped is not a finished run, and its
	// output is the noise of a shutdown the reader asked for, so neither is kept.
	if interrupted {
		return errors.New("interrupted")
	}
	// The delay expiring is the IDE having exited on its own terms, with
	// something it started still holding the output. That is reported by os/exec
	// only for a process that succeeded, so a real failure still arrives as its
	// exit status. Reporting it as a failed run would throw away a complete set of
	// results over a process that has nothing left to say, so it is downgraded
	// to a line: the reader is owed an explanation for the pause they just sat
	// through, and told that something the run started is still on the machine.
	if errors.Is(err, exec.ErrWaitDelay) {
		fmt.Fprintf(progress, "warning  the IDE exited but a process it started still holds its output — carrying on after %s\n", waitDelay)
		err = nil
	}
	if err != nil {
		_, _ = io.Copy(progress, &kept)
		return fmt.Errorf("%s: %v", filepath.Join(j.IDE.Home, "bin", "inspect.sh"), err)
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) == 0 {
		// The IDE exits 0 even when it analyzed nothing. Named against j.Out,
		// which is the directory the banner told the reader about and the one
		// they will go looking in; the staging directory is gone by then.
		_, _ = io.Copy(progress, &kept)
		return fmt.Errorf("the IDE exited 0 but wrote nothing to %s (run with -vv to see its output)", j.Out)
	}
	if err := os.WriteFile(filepath.Join(out, Marker), nil, 0o644); err != nil {
		return err
	}
	// Only here, with a whole result set staged, do the previous results leave
	// their place: into the staging directory the deferred cleanup takes with
	// them. Everything that went wrong above therefore left the last finished
	// run where --cache can still find it. What is left is the gap between one
	// rename and the next: a run killed inside it leaves no results at all,
	// which is the answer --cache refuses rather than the one it renders wrongly.
	if err := os.Rename(j.Out, filepath.Join(stage, "replaced")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(out, j.Out)
}

// Marker is what a finished run leaves in its output directory. The rename
// above already keeps a half-written directory out of that place, so this is a
// second lock on the same door: a results directory that arrived any other way —
// hand-assembled, restored from a backup, left in place by an older build that
// wrote its results directly — is refused rather than read. Reporting "no
// findings" about a run that never finished is the one wrong answer this
// program must not give, and a file costs nothing beside it. Named without a
// .json suffix so that results.Parse walks past it.
const Marker = ".complete"

// HasOutput reports whether dir holds the results of a run that reached the
// end, which is what --cache may render. Emptiness cannot be the test either
// way: findings land in one file per inspection that fired, so a scope with
// nothing wrong in it leaves only .descriptions.json behind, and reading a
// half-written directory as a clean run is exactly the mistake to avoid.
func HasOutput(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, Marker))
	return err == nil
}
