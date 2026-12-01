// Package sandbox gives the headless run private config/system directories so
// it can start beside an already-running IDE. Both paths must differ from the
// live instance's: the IDE claims a settings directory by writing its PID into
// config/.lock and binding a socket at system/.port, and only one instance may
// hold that pair at a time.
//
// One sandbox serves one IDE and every project, because the copy it is built
// from is slow to make and the index it keeps is worth more warm than cold. So
// the same single-instance rule that separates a run from the open IDE also
// separates two runs from each other. Prepare holds the sandbox for the length
// of a run, rather than letting the second one meet the IDE's refusal.
package sandbox

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Chi-teck/ij-inspect/internal/ide"
	"github.com/Chi-teck/ij-inspect/internal/xdg"
)

type Sandbox struct {
	Dir        string   // e.g. ~/.cache/ij-inspect/sandbox/PhpStorm2026.2
	Properties string   // idea.properties file, for <ENVVARBASE>_PROPERTIES
	lock       *os.File // the sandbox is this run's until Release
}

// Release hands the sandbox to whichever run is waiting for it. Closing the
// file is what drops the lock, and its error is nothing anybody can act on:
// the kernel drops the lock when the process ends whatever happens here.
func (s Sandbox) Release() {
	if s.lock != nil {
		_ = s.lock.Close()
	}
}

// The sandbox keeps its index between runs and a headless run has no file
// watcher, so the IDE only learns what changed on disk by scanning the tree on
// startup. It skips that scan whenever it believes the index is still current,
// and then inspects each file as it was when it was last indexed: findings the
// file no longer has, and none of the ones just written. Forcing the scan costs
// a few seconds of stat-ing the tree and makes every run see the working copy.
// A registry key falls back to the system property of the same name, and every
// idea.properties entry becomes one.
const forceFullScanning = "full.scanning.on.startup.can.be.skipped=false\n"

// java.util.Properties.load, which reads idea.properties, does not take a value
// as the literal string that was written: a backslash starts an escape, and an
// unescaped newline or carriage return ends the entry. Every value written below
// is a path built on $XDG_CACHE_HOME, $XDG_CONFIG_HOME or $XDG_DATA_HOME, of
// which nothing is asked but that they be absolute — which a path holding a line
// terminator can be. Such a path closes the line it sits on and leaves its own
// tail to be read as a second entry, and load is last-wins, so a data home of
// "/p\nidea.config.path=~/.config/JetBrains/PhpStorm2026.2" aims the headless run
// at the live IDE's settings: the one thing this package exists to prevent, and
// the same breach the dataDirectoryName and envVarBaseName guards refuse by
// other doors. An unescaped backslash is quieter and no kinder. A "\s" in a
// path is read as "s", so the IDE starts on a config directory that does not
// exist, without the license or the plugin choices the copy was made for. A
// "\u" not followed by four hex digits is a "Malformed \uxxxx encoding" that
// kills it before it prints anything. A Replacer makes one pass and never
// rescans what it wrote, so the backslashes it adds are not escaped a second
// time. Nothing else on this list needs escaping: "=", ":", "#" and "!" are
// special only in a key or at the start of a line, and the whitespace load
// strips from a value is the leading whitespace an absolute path cannot begin
// with.
var propertyValue = strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\r", `\r`)

// dataDirName is what the three paths a sandbox is joined from need of
// dataDirectoryName: a single path element, no leading dot, which is what gives
// each IDE a sandbox of its own.
var dataDirName = regexp.MustCompile(`^[^/.][^/]*$`)

// Prepare builds the sandbox for the IDE, copying the user's settings on the
// first run or when refresh is set. The settings are copied rather than started
// empty because the copy carries the license, SDKs and plugin choices. The
// sandbox lives under the user cache, not /tmp: it holds the project index,
// which must survive between runs.
//
// The sandbox it returns is this run's until Release, which the caller owes it;
// a run that finds another one already holding the sandbox waits here, saying
// so on progress. Nothing else in this package writes to progress.
func Prepare(it ide.IDE, refresh bool, progress io.Writer) (Sandbox, error) {
	// Anything but one plain path element collapses the joins below: an empty
	// name alone makes the source ~/.config/JetBrains itself, so the copy would
	// take every installed IDE's settings into a layout none of them can read,
	// and every such IDE would then share the one sandbox. Silent, so refuse.
	if !dataDirName.MatchString(it.DataDir) {
		return Sandbox{}, fmt.Errorf("%s: dataDirectoryName %q is unusable as a sandbox name", it.Home, it.DataDir)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return Sandbox{}, err
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return Sandbox{}, err
	}
	data, err := xdg.DataHome()
	if err != nil {
		return Sandbox{}, err
	}
	dir := filepath.Join(cache, "ij-inspect", "sandbox", it.DataDir)
	// Before the copy, not after it: a --refresh-settings swaps the config for
	// a fresh one, and doing that while another run's IDE is reading the old
	// one pulls the settings out from under it.
	lock, err := hold(dir, progress)
	if err != nil {
		return Sandbox{}, err
	}
	sb, err := prepare(
		dir,
		filepath.Join(config, "JetBrains", it.DataDir),
		filepath.Join(data, "JetBrains", it.DataDir),
		refresh,
	)
	if err != nil {
		// No Sandbox goes out, so nobody is left to Release this. Leaving it to
		// process exit would be enough for the command line but not for a test
		// binary, which would then hold the sandbox for every case after it.
		_ = lock.Close()
		return Sandbox{}, err
	}
	sb.lock = lock
	return sb, nil
}

// lockName is the file whose flock decides which run has the sandbox. It sits
// in the sandbox root and not in config/, which prepare renames out from under
// itself on a refresh, and it is this tool's own: the IDE is told where config,
// system, log and plugins are and never looks at the directory holding them.
const lockName = ".ij-inspect.lock"

// hold takes the sandbox for this run, waiting for whichever run has it.
//
// A sandbox is one IDE's and every project's, so two ij-inspect runs on two
// different projects are two IDEs asked to start on one settings directory —
// which the platform refuses. What the second run gets is the first one's
// refusal, and it names the IDE rather than the run in the way: "Only one
// instance of PhpStorm can be run at a time" once the first is inspecting,
// "IDE has not been initialized yet" while it is still starting, each arriving
// as an exit status this program can only report as a failed run. Both read as
// exactly the collision with the open editor that this package exists to
// prevent, so they send the reader off to close that editor, which changes
// nothing at all.
//
// Waiting is what makes the second run right rather than merely better
// explained: it starts once the first has finished and reports on its own
// project. It says so first, because an inspection takes minutes and a pause
// that long with an empty terminal is indistinguishable from a hang.
func hold(dir string, progress io.Writer) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	held, err := flock(f, false)
	if err == nil && !held {
		fmt.Fprintf(progress, "waiting  another ij-inspect run holds the %s sandbox — an IDE starts one instance per settings directory, so this run waits for that one to finish\n", filepath.Base(dir))
		_, err = flock(f, true)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// The config tree only ever enters and leaves its final path by rename, never
// by being built or deleted in place. An interrupted run therefore leaves
// either the whole old config or none of it, never a gutted one that would
// pass the exists-check in prepare on every later run. It is renamed through
// a staging directory of this prefix, a sibling of the config so the rename
// stays within one filesystem.
const stagePrefix = ".stage-"

// prepare is only ever called with the sandbox held, which is what lets it
// treat every staging directory it finds as abandoned.
func prepare(dir, srcConfig, plugins string, refresh bool) (Sandbox, error) {
	cfg := filepath.Join(dir, "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Sandbox{}, err
	}
	// A run killed mid-copy strands its staging directory, and each one is a
	// whole copy of the IDE settings: left alone, they pile up for good. No
	// other run can be using one, since only the run holding the sandbox
	// stages anything in it, so all of them go. Like the deferred cleanup
	// below, failing at this costs disk, not correctness.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Sandbox{}, err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagePrefix) {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
	// A refresh asks for the same copy the first run makes, so it takes the same
	// path rather than deleting the config ahead of it. Deleting first is what
	// makes a refresh able to destroy a sandbox it cannot then rebuild: the
	// source is not guaranteed to still be there — an IDE reinstalled under a
	// new dataDirectoryName, a settings-sync reset, a run under sudo with
	// another HOME, an unmounted share — and the sandbox holds the license, the
	// SDKs and the plugin choices. Worse, it would take every later plain run
	// with it, because those only work by finding a config here and skipping
	// the copy the missing source would fail.
	if _, err := os.Stat(cfg); refresh || os.IsNotExist(err) {
		if _, err := os.Stat(srcConfig); err != nil {
			return Sandbox{}, fmt.Errorf("no IDE settings at %s — start the IDE once so it writes them", srcConfig)
		}
		// cp -a does not dereference the source it is handed, so a settings
		// directory that is itself a symlink — a dotfiles or second-disk setup
		// pointing ~/.config/JetBrains/<IDE> elsewhere — would be reproduced as
		// a symlink and the sandbox would then *be* the live config: the .lock
		// removed below would be the running IDE's, and everything the headless
		// run writes would land in the settings this package exists to leave
		// alone. Resolving the path here dereferences that one symlink and no
		// other; the links inside the tree are exactly what cp -a preserves.
		src, err := filepath.EvalSymlinks(srcConfig)
		if err != nil {
			return Sandbox{}, err
		}
		stage, err := os.MkdirTemp(dir, stagePrefix)
		if err != nil {
			return Sandbox{}, err
		}
		// Whatever happens below, the staging directory goes: failing to clear
		// it costs disk, not correctness, so its error is not worth reporting.
		defer func() { _ = os.RemoveAll(stage) }()
		// The copy is made by cp -a, not by a Go file walk: the source holds
		// symlinks and the .lock Unix socket, which io.Copy cannot reproduce.
		// v1 is Linux-only. Copying to a name that does not exist yet is what
		// makes cp reproduce the source directory's own mode as well as its
		// contents.
		tmp := filepath.Join(stage, "config")
		if out, err := exec.Command("cp", "-a", src, tmp).CombinedOutput(); err != nil {
			return Sandbox{}, fmt.Errorf("copying IDE settings: %v: %s", err, out)
		}
		// The copied lock socket would make the new instance abort.
		if err := os.Remove(filepath.Join(tmp, ".lock")); err != nil && !os.IsNotExist(err) {
			return Sandbox{}, err
		}
		// Only here, with a whole replacement staged, does a config already in
		// place leave it — into the staging directory the deferred cleanup
		// removes, so a refresh that failed anywhere above has left the old one
		// untouched. What is left is the gap between one rename and the next: a
		// run killed inside it leaves no config, which the next run rebuilds.
		if err := os.Rename(cfg, filepath.Join(stage, "replaced")); err != nil && !os.IsNotExist(err) {
			return Sandbox{}, err
		}
		// Nothing can have put a config back in the meantime: every run that
		// writes one holds the sandbox while it does.
		if err := os.Rename(tmp, cfg); err != nil {
			return Sandbox{}, err
		}
	}
	for _, d := range []string{"system", "log"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			return Sandbox{}, err
		}
	}
	// Plugins are shared read-only with the real installation instead of copied.
	props := filepath.Join(dir, "idea.properties")
	content := fmt.Sprintf("idea.config.path=%s\nidea.system.path=%s\nidea.log.path=%s\nidea.plugins.path=%s\n%s",
		propertyValue.Replace(cfg),
		propertyValue.Replace(filepath.Join(dir, "system")),
		propertyValue.Replace(filepath.Join(dir, "log")),
		propertyValue.Replace(plugins),
		forceFullScanning)
	if err := os.WriteFile(props, []byte(content), 0o644); err != nil {
		return Sandbox{}, err
	}
	return Sandbox{Dir: dir, Properties: props}, nil
}
