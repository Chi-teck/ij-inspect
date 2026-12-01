package sandbox

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Chi-teck/ij-inspect/internal/ide"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func stages(t *testing.T, dir string) []string {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(dir, stagePrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return left
}

func TestPrepare(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "JetBrains", "TestIDE2026.1")
	write(t, filepath.Join(src, "options", "editor.xml"), "<xml/>")
	write(t, filepath.Join(src, ".lock"), "")
	if err := os.Symlink("options/editor.xml", filepath.Join(src, "link.xml")); err != nil {
		t.Fatal(err)
	}
	plugins := filepath.Join(tmp, "plugins")
	dir := filepath.Join(tmp, "sandbox")

	sb, err := prepare(dir, src, plugins, false)
	if err != nil {
		t.Fatal(err)
	}
	if sb.Dir != dir {
		t.Errorf("Dir = %q, want %q", sb.Dir, dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "options", "editor.xml")); err != nil {
		t.Error("config not copied:", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "config", ".lock")); !os.IsNotExist(err) {
		t.Error(".lock survived the copy")
	}
	if fi, err := os.Lstat(filepath.Join(dir, "config", "link.xml")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink not preserved as a symlink")
	}
	for _, d := range []string{"system", "log"} {
		if fi, err := os.Stat(filepath.Join(dir, d)); err != nil || !fi.IsDir() {
			t.Errorf("%s/ not created", d)
		}
	}
	want := "idea.config.path=" + filepath.Join(dir, "config") + "\n" +
		"idea.system.path=" + filepath.Join(dir, "system") + "\n" +
		"idea.log.path=" + filepath.Join(dir, "log") + "\n" +
		"idea.plugins.path=" + plugins + "\n" +
		"full.scanning.on.startup.can.be.skipped=false\n"
	got, err := os.ReadFile(sb.Properties)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("idea.properties:\n%s\nwant:\n%s", got, want)
	}

	// A second call must not re-copy: the sandbox holds a warm index.
	write(t, filepath.Join(src, "options", "new.xml"), "")
	if _, err := prepare(dir, src, plugins, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "options", "new.xml")); !os.IsNotExist(err) {
		t.Error("second call re-copied the source")
	}

	if _, err := prepare(dir, src, plugins, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "options", "new.xml")); err != nil {
		t.Error("refresh=true did not re-copy")
	}
	if left := stages(t, dir); len(left) != 0 {
		t.Errorf("staging directories left behind: %v", left)
	}
}

// A killed run can strand a staging directory holding a half-copied config.
// The next run must build its own rather than adopt or trip over that one, and
// clear the stranded one away: each is a whole copy of the IDE settings.
func TestPrepareStaleStage(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "JetBrains", "TestIDE2026.1")
	write(t, filepath.Join(src, "options", "editor.xml"), "<xml/>")
	dir := filepath.Join(tmp, "sandbox")
	write(t, filepath.Join(dir, stagePrefix+"stale", "config", "half.xml"), "")

	if _, err := prepare(dir, src, filepath.Join(tmp, "plugins"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "options", "editor.xml")); err != nil {
		t.Error("config not copied:", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "half.xml")); !os.IsNotExist(err) {
		t.Error("the stranded staging directory was adopted as the config")
	}
	if left := stages(t, dir); len(left) != 0 {
		t.Errorf("stranded staging directories left behind: %v", left)
	}
}

// Two first runs racing must both end up with the same whole config. The
// sandbox lock is what serializes them, so the second finds the first's copy
// and keeps it, and none clears away a staging directory another is still
// filling.
func TestPrepareConcurrent(t *testing.T) {
	tmp := t.TempDir()
	for _, v := range []string{"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(v, filepath.Join(tmp, v))
	}
	it := ide.IDE{DataDir: "TestIDE2026.1"}
	write(t, filepath.Join(tmp, "XDG_CONFIG_HOME", "JetBrains", it.DataDir, "options", "editor.xml"), "<xml/>")

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, 4)
	dirs := make([]string, len(errs))
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			sb, err := Prepare(it, false, io.Discard)
			sb.Release()
			dirs[i], errs[i] = sb.Dir, err
		}()
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := dirs[0]
	if _, err := os.Stat(filepath.Join(dir, "config", "options", "editor.xml")); err != nil {
		t.Error("config not copied:", err)
	}
	if left := stages(t, dir); len(left) != 0 {
		t.Errorf("staging directories left behind: %v", left)
	}
}

// A sandbox is one IDE's and every project's, so two ij-inspect runs on two
// different projects are two IDEs asked to start on one settings directory,
// which the platform refuses: the second one's IDE exits with "Only one
// instance of PhpStorm can be run at a time" — a message about the IDE and not
// about the run in the way, so it reads as the collision with the open editor
// that this package exists to prevent. The second run has to wait for the
// first, and to say that it is waiting rather than sit silent for the minutes
// an inspection takes.
func TestPrepareSerializesRuns(t *testing.T) {
	tmp := t.TempDir()
	for _, v := range []string{"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(v, filepath.Join(tmp, v))
	}
	it := ide.IDE{DataDir: "TestIDE2026.1"}
	write(t, filepath.Join(tmp, "XDG_CONFIG_HOME", "JetBrains", it.DataDir, "options", "editor.xml"), "<xml/>")

	first, err := Prepare(it, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	// The lock belongs to the open file, not to the process, so a second
	// Prepare in this same test binary contends for it exactly as a second
	// ij-inspect on the machine would.
	var notice bytes.Buffer
	done := make(chan error, 1)
	go func() {
		second, err := Prepare(it, false, &notice)
		second.Release()
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatal("the second run took the sandbox the first still holds:", err)
	case <-time.After(200 * time.Millisecond):
	}

	first.Release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the second run never got the sandbox the first released")
	}
	// Read only after the channel receive above, which publishes the writes.
	if got := notice.String(); !strings.Contains(got, "waiting") || !strings.Contains(got, it.DataDir) {
		t.Errorf("the wait was not explained; progress held %q", got)
	}
}

// Discovery reads XDG_DATA_HOME through internal/xdg; the sandbox must find
// the plugins of the very install discovery found, so it reads the same place.
func TestPrepareUsesDataHome(t *testing.T) {
	tmp := t.TempDir()
	for _, v := range []string{"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(v, filepath.Join(tmp, v))
	}
	it := ide.IDE{DataDir: "TestIDE2026.1"}
	write(t, filepath.Join(tmp, "XDG_CONFIG_HOME", "JetBrains", it.DataDir, "options", "editor.xml"), "<xml/>")

	sb, err := Prepare(it, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Release()
	props, err := os.ReadFile(sb.Properties)
	if err != nil {
		t.Fatal(err)
	}
	want := "idea.plugins.path=" + filepath.Join(tmp, "XDG_DATA_HOME", "JetBrains", it.DataDir) + "\n"
	if !strings.Contains(string(props), want) {
		t.Errorf("idea.properties:\n%s\nwant a line %s", props, want)
	}
}

// Every value in idea.properties is a path the environment shapes, and the IDE
// reads the file with java.util.Properties.load, to which a value is an escaped
// string and not a literal one. $XDG_DATA_HOME only has to be absolute, so it
// can carry a newline; unescaped, that ends the idea.plugins.path line and hands
// its tail to load as a second idea.config.path, which — load being last-wins —
// points the headless run at the live IDE's settings. A backslash is the quiet
// half of the same bug: dropped, the config path names a directory that does not
// exist, and "\u" without four hex digits after it kills the IDE outright.
func TestPrepareEscapesProperties(t *testing.T) {
	tmp := t.TempDir()
	for _, v := range []string{"XDG_CACHE_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(v, filepath.Join(tmp, v))
	}
	it := ide.IDE{DataDir: "TestIDE2026.1"}
	write(t, filepath.Join(tmp, "XDG_CONFIG_HOME", "JetBrains", it.DataDir, "options", "editor.xml"), "<xml/>")
	live := filepath.Join(tmp, "live", "config")
	t.Setenv("XDG_DATA_HOME", "/data\nidea.config.path="+live+"\rback\\slash")

	sb, err := Prepare(it, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Release()
	got, err := os.ReadFile(sb.Properties)
	if err != nil {
		t.Fatal(err)
	}
	want := "idea.config.path=" + filepath.Join(sb.Dir, "config") + "\n" +
		"idea.system.path=" + filepath.Join(sb.Dir, "system") + "\n" +
		"idea.log.path=" + filepath.Join(sb.Dir, "log") + "\n" +
		`idea.plugins.path=/data\nidea.config.path=` + live + `\rback\\slash/JetBrains/` + it.DataDir + "\n" +
		"full.scanning.on.startup.can.be.skipped=false\n"
	if string(got) != want {
		t.Errorf("idea.properties:\n%s\nwant:\n%s", got, want)
	}
	// Said without relying on the exact spelling above: whatever the environment
	// carried, only the sandbox may open a line of its own.
	for _, line := range strings.Split(string(got), "\n") {
		if strings.HasPrefix(line, "idea.config.path=") && line != "idea.config.path="+filepath.Join(sb.Dir, "config") {
			t.Errorf("a value injected the line %q", line)
		}
	}
}

// A dataDirectoryName that is not one plain path element collapses the joins in
// Prepare: an empty one makes the source ~/.config/JetBrains itself, which
// copies every IDE's settings into a sandbox every such IDE then shares.
func TestPrepareRefusesBadDataDir(t *testing.T) {
	tmp := t.TempDir()
	for _, v := range []string{"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(v, filepath.Join(tmp, v))
	}
	for _, bad := range []string{"", ".", "..", "TestIDE/../..", "/etc"} {
		_, err := Prepare(ide.IDE{Home: "/opt/fake", DataDir: bad}, false, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "dataDirectoryName") {
			t.Errorf("DataDir %q: want the dataDirectoryName guard to refuse, got %v", bad, err)
		}
	}
}

// A settings directory that is itself a symlink — the dotfiles or second-disk
// setup that points ~/.config/JetBrains/<IDE> at another tree — must still be
// copied, never linked to. A sandbox that is a symlink to the live config *is*
// the live config: the .lock removed after the copy would be the running IDE's,
// and every write of the headless run would land in the user's real settings.
func TestPrepareSymlinkedSource(t *testing.T) {
	tmp := t.TempDir()
	live := filepath.Join(tmp, "dotfiles", "TestIDE2026.1")
	write(t, filepath.Join(live, "options", "editor.xml"), "<xml/>")
	write(t, filepath.Join(live, ".lock"), "")
	if err := os.Symlink("options/editor.xml", filepath.Join(live, "link.xml")); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(tmp, "JetBrains", "TestIDE2026.1")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(live, src); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "sandbox")

	if _, err := prepare(dir, src, filepath.Join(tmp, "plugins"), false); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config")
	fi, err := os.Lstat(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		t.Error("the sandbox config is a symlink to the live one")
	}
	if _, err := os.Stat(filepath.Join(live, ".lock")); err != nil {
		t.Error("the running IDE's .lock was removed:", err)
	}
	if _, err := os.Lstat(filepath.Join(cfg, ".lock")); !os.IsNotExist(err) {
		t.Error(".lock survived the copy")
	}
	// Only the source directory itself is dereferenced; the links inside the
	// tree are exactly what cp -a preserves.
	if fi, err := os.Lstat(filepath.Join(cfg, "link.xml")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink inside the config not preserved as a symlink")
	}
	// Whatever the headless run writes has to stay inside the sandbox.
	write(t, filepath.Join(cfg, "options", "headless.xml"), "")
	if _, err := os.Stat(filepath.Join(live, "options", "headless.xml")); !os.IsNotExist(err) {
		t.Error("a write to the sandbox config landed in the live one")
	}
}

func TestPrepareMissingSource(t *testing.T) {
	tmp := t.TempDir()
	if _, err := prepare(filepath.Join(tmp, "sb"), filepath.Join(tmp, "nope"), "", false); err == nil {
		t.Fatal("expected an error for a missing source config")
	}
}

// A refresh that cannot build a replacement must leave the sandbox as it was.
// The source is not guaranteed to still be there — an IDE reinstalled under a
// new dataDirectoryName, a settings-sync reset, a run under sudo with another
// HOME — and the sandbox holds the license, SDKs and plugin choices. Clearing
// the config before checking would lose all of that to a copy that then cannot
// happen. It would break every later plain run as well, because those work only
// by finding a config and skipping the copy the missing source fails.
func TestPrepareRefreshMissingSource(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "JetBrains", "TestIDE2026.1")
	write(t, filepath.Join(src, "options", "editor.xml"), "<xml/>")
	dir := filepath.Join(tmp, "sandbox")
	plugins := filepath.Join(tmp, "plugins")

	if _, err := prepare(dir, src, plugins, false); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}

	if _, err := prepare(dir, src, plugins, true); err == nil {
		t.Fatal("expected an error for a missing source config")
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "options", "editor.xml")); err != nil {
		t.Error("the failed refresh destroyed the config it could not rebuild:", err)
	}
	if _, err := prepare(dir, src, plugins, false); err != nil {
		t.Error("a plain run after a failed refresh:", err)
	}
	if left := stages(t, dir); len(left) != 0 {
		t.Errorf("staging directories left behind: %v", left)
	}
}

// The same holds once the copy is under way: the replacement is staged whole
// and swapped in only at the very end, so a refresh failing anywhere in between
// still leaves the old config in place. The failure is injected through the
// .lock cleanup — a .lock that is a non-empty directory survives cp -a and then
// cannot be removed — because that is the last step before the swap.
func TestPrepareRefreshFailedCopy(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "JetBrains", "TestIDE2026.1")
	write(t, filepath.Join(src, "options", "editor.xml"), "<xml/>")
	dir := filepath.Join(tmp, "sandbox")
	plugins := filepath.Join(tmp, "plugins")

	if _, err := prepare(dir, src, plugins, false); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(src, ".lock", "occupied"), "")

	if _, err := prepare(dir, src, plugins, true); err == nil {
		t.Fatal("expected the .lock cleanup to fail the refresh")
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "options", "editor.xml")); err != nil {
		t.Error("the failed refresh left no sandbox config:", err)
	}
	if left := stages(t, dir); len(left) != 0 {
		t.Errorf("staging directories left behind: %v", left)
	}
}
