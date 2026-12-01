package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/Chi-teck/ij-inspect/internal/config"
	"github.com/Chi-teck/ij-inspect/internal/filter"
	"github.com/Chi-teck/ij-inspect/internal/ide"
	"github.com/Chi-teck/ij-inspect/internal/report"
	"github.com/Chi-teck/ij-inspect/internal/results"
	"github.com/Chi-teck/ij-inspect/internal/run"
	"github.com/Chi-teck/ij-inspect/internal/sandbox"
)

// Stamped in by -ldflags "-X main.version=..." for the released archives. Left
// empty everywhere else, where buildVersion falls back to the module version
// the toolchain records — what a binary installed with `go install` carries.
var version string

// buildVersion is what --version and the banner report.
func buildVersion() string {
	if version != "" {
		return version
	}
	// (devel) is what a build from a working tree gets; it says less than "dev".
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

const help = `ij-inspect — run JetBrains IDE inspections from the command line,
             without closing the IDE you have open.

USAGE
  ij-inspect [flags] [path]

  path defaults to the current directory. The project root is found by walking
  up from it to a .idea directory; if path is below that root, only path is
  analyzed. So run it at the root for everything, in a subdirectory for a
  quick pass.

  What is reported is configured in ij-inspect.yml — see --init.

FLAGS
  -i, --ide PATH         IDE installation to use, overriding both the guess
                         made from the project's marker files and its refusal
                         to guess; also the only way to name an installation
                         inside the project, which ij-inspect.yml may not do
      --config PATH      read this config file instead of the project root's
                         ij-inspect.yml; its paths stay root-relative
      --cache            do not start the IDE; re-read the results of the
                         previous run and apply the current config to them
      --refresh-settings force a re-copy of the IDE settings into the sandbox
      --color WHEN       when to color the report: auto (default), always, never
      --list-ides        list detected IDE installations and exit
      --init             write a commented ij-inspect.yml into the project
                         root and exit; with --config PATH, write it there
                         instead — the one way to write one outside a project
  -v, --verbose          show what is happening; repeat for raw IDE output
      --version          print version and exit
  -h, --help             print this help and exit

  Findings go to stdout, the banner and progress to stderr, so ` + "`2>/dev/null`" + `
  silences the latter and a pipe keeps working. Color is decided per stream:
  on for a terminal, off when piped or NO_COLOR is set.

EXIT CODES
  0  no findings after filtering
  1  findings after filtering
  2  usage error or invalid config
  3  the run itself failed (no .idea above the path, no IDE found or none
     that can read this project, IDE crashed or was interrupted, produced no
     output, or an external quality tool could not start)

  3 outranks 1: a run with both findings and a failed tool exits 3, printing
  the findings without the verdict line. The failure is part of the results,
  so --cache repeats it — no ignore: rule reaches it — until a fresh run.

EXAMPLES
  ij-inspect                        analyze the project you are standing in
  ij-inspect app/modules/acme_api   analyze one subdirectory of it
  ij-inspect --cache                re-apply an edited config, no IDE, instant
  ij-inspect --init                 create the config file to edit
`

type options struct {
	idePath    string
	configPath string
	cache      bool
	refresh    bool
	color      string
	listIDEs   bool
	initCfg    bool
	verbosity  int
	version    bool
	help       bool
}

func main() { os.Exit(cli(os.Args[1:], os.Stdout, os.Stderr)) }

func cli(args []string, stdout, stderr io.Writer) int {
	// pflag rather than the standard flag package: it gives real POSIX
	// semantics — -i and --ide are one flag with two spellings, -vv bundles,
	// and flags may follow the path instead of having to precede it. The
	// usage strings stay empty; the help text below is written by hand and
	// the one pflag generates is never printed.
	fs := pflag.NewFlagSet("ij-inspect", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var o options
	fs.StringVarP(&o.idePath, "ide", "i", "", "")
	fs.StringVar(&o.configPath, "config", "", "")
	fs.BoolVar(&o.cache, "cache", false, "")
	fs.BoolVar(&o.refresh, "refresh-settings", false, "")
	fs.StringVar(&o.color, "color", "auto", "")
	fs.BoolVar(&o.listIDEs, "list-ides", false, "")
	fs.BoolVar(&o.initCfg, "init", false, "")
	fs.CountVarP(&o.verbosity, "verbose", "v", "")
	fs.BoolVar(&o.version, "version", false, "")
	fs.BoolVarP(&o.help, "help", "h", false, "")

	if err := fs.Parse(args); err != nil {
		return usage(stderr, err.Error())
	}

	// These two answer questions about the program rather than act on the
	// surrounding flags, and the moment a command line needs explaining is the
	// moment --help has to still work; they are the only ones that run before
	// the checks below.
	switch {
	case o.help:
		fmt.Fprint(stdout, help)
		return 0
	case o.version:
		fmt.Fprintln(stdout, "ij-inspect "+buildVersion())
		return 0
	}

	// Every check that reads more than one flag lives here, above the dispatch,
	// so that a command line gets the same answer whichever mode it names:
	// --init used to write its template and exit 0 over contradictions a run
	// refuses, and --list-ides listed IDEs happily with a --color nobody could
	// parse. -v and --color are the exceptions each mode does tolerate: they
	// shape output rather than say what to do.
	if o.color != "auto" && o.color != "always" && o.color != "never" {
		return usage(stderr, fmt.Sprintf("--color: %q is not auto, always or never", o.color))
	}
	if fs.NArg() > 1 {
		return usage(stderr, fmt.Sprintf("expected at most one path, got %d", fs.NArg()))
	}
	switch {
	case o.listIDEs && o.initCfg:
		return usage(stderr, "--list-ides and --init are each a mode of their own; run them one at a time")
	case o.listIDEs:
		// It reports what this machine has installed. No project is read, so
		// nothing that describes one reaches it — a path included.
		if f := given(fs, "ide", "config", "cache", "refresh-settings"); f != "" {
			return usage(stderr, f+" means nothing to --list-ides, which only reports what is installed")
		}
		if fs.NArg() == 1 {
			return usage(stderr, "--list-ides takes no path: what is installed does not depend on the project")
		}
	case o.initCfg:
		// --config moves the template to where it will be read from; the rest
		// of the flags belong to a run, and --init never starts one.
		if f := given(fs, "ide", "cache", "refresh-settings"); f != "" {
			return usage(stderr, f+" means nothing to --init, which only writes the config template")
		}
		// A path and --config are two answers to the one question --init asks,
		// where does the file go, and the two do not agree: a path is resolved
		// to the project root above it, while --config is taken as typed —
		// against the cwd — because that is how a run resolves it, and a
		// template has to land where the command line that reads it looks. So
		// --init --config ci.yml proj would write ./ci.yml and quietly drop the
		// proj it was told; refused instead, since the honest reading, proj's
		// own ci.yml, is spelled --config proj/ci.yml and needs no path at all.
		if o.configPath != "" && fs.NArg() == 1 {
			return usage(stderr, "--init: --config already names the file to write, so a path names a second place for it; give one or the other")
		}
	case o.cache && (o.idePath != "" || o.refresh):
		return usage(stderr, "--cache never starts an IDE, so -i/--ide and --refresh-settings mean nothing with it")
	}

	if o.listIDEs {
		// The globs are named here rather than inside listIDEs, the way the ones
		// Guess works from are named at its call site below: what the program
		// looks at is the command line's business, and a listing that reaches into
		// the machine's own /opt on its own is one nothing can state the whole of —
		// this test suite included.
		return listIDEs(stdout, ide.DefaultGlobs())
	}

	if o.initCfg {
		// --config names the file outright, so nothing else is consulted and no
		// project root is looked for: it is the way to write a template for a
		// directory that is not a project yet, or beside one rather than in it.
		p := o.configPath
		if p == "" {
			// Otherwise the template goes to the project root, the only place a
			// run ever reads one from unasked. Which makes a missing root fatal
			// rather than a reason to fall back on the directory named: writing
			// there would leave a file every later run walks straight past on
			// its way to failing on the same missing .idea, and say by exiting 0
			// that the project is now configured.
			dir := "."
			if fs.NArg() == 1 {
				dir = fs.Arg(0)
				if _, err := os.Stat(dir); err != nil {
					fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
					return 2
				}
			}
			root, _, err := ide.FindRoot(dir)
			if err != nil {
				fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
				fmt.Fprintf(stderr, "  %s belongs in the project root, the directory holding .idea; --config PATH writes one anywhere\n", config.File)
				return 2
			}
			p = filepath.Join(root, config.File)
		}
		// Absolute whichever branch filled it in. The root one already is,
		// having come through FindRoot, and printing the other as typed made the
		// one line --init outputs mean different things on different runs: a
		// bare ci.yml reads as a file in the cwd, which is where it landed only
		// because that is what --config happened to say this time.
		abs, err := filepath.Abs(p)
		if err != nil {
			fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
			return 2
		}
		if err := config.Init(abs); err != nil {
			fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
			return 2
		}
		fmt.Fprintln(stdout, abs)
		return 0
	}

	// Resolved per stream: the report goes to stdout and the banner to stderr,
	// so `ij-inspect | less` must strip the report's color while `2>log` keeps
	// escape codes out of the log.
	outOpts, errOpts := streamOptions(o.color, stdout), streamOptions(o.color, stderr)

	target := "."
	if fs.NArg() == 1 {
		target = fs.Arg(0)
	}
	if _, err := os.Stat(target); err != nil {
		fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
		return 2
	}
	root, sub, err := ide.FindRoot(target)
	if err != nil {
		fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
		return 3
	}
	var cfg config.Config
	if o.configPath != "" {
		cfg, err = config.LoadFile(o.configPath)
	} else {
		cfg, err = config.Load(root)
	}
	if err != nil {
		fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
		return 2
	}

	out, err := run.ResultsDir(root, sub)
	if err != nil {
		fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
		return 3
	}
	banner := report.Banner{Version: buildVersion(), Project: root, Scope: sub, Config: configSource(root, cfg)}

	if o.cache {
		report.RenderBanner(stderr, banner, errOpts)
		if o.verbosity >= 1 {
			report.Detail(stderr, errOpts, "Results", out)
		}
		report.Rule(stderr, errOpts)
		if !run.HasOutput(out) {
			fmt.Fprintf(stderr, "ij-inspect: no results of a finished run at %s — run once without --cache\n", out)
			return 3
		}
		return render(out, root, cfg, outOpts, stdout, stderr)
	}

	var it ide.IDE
	var note string
	if o.idePath == "" && cfg.IDE != "" { // --ide overrides ide:, ide: overrides the guess
		p := fromRoot(root, cfg.IDE)
		// ij-inspect.yml travels with the project, so without this a repository
		// would choose the program that runs on the machine of everyone who
		// clones it: ship tools/fakeide holding any parseable product-info.json
		// and an executable bin/inspect.sh, point ide: at it, and the run starts
		// that instead of an IDE — silently, since it then reports a clean
		// project. An IDE is installed on the machine and is never repository
		// content, so a value that lands inside the project is refused: no config
		// file may name a program it also gets to write. -i/--ide stays open for
		// that path, being typed by whoever runs the command — the consent a
		// committed file cannot give on their behalf.
		//
		// This closes one door, not every door. Inspecting a checkout runs the
		// checkout's own code by design: its committed .idea names the phpcs and
		// php it runs, often under vendor/bin, and its committed profile turns
		// those tools on. An untrusted checkout is no safer to inspect than to
		// build; what this keeps is the choice of IDE out of the repository.
		if insideRoot(root, p) {
			fmt.Fprintf(stderr, "ij-inspect: %s: ide: %s is inside the project — a committed config file may not choose the program that runs\n", cfg.Source, cfg.IDE)
			fmt.Fprintln(stderr, "  an IDE installation lives on the machine, not in a repository; run one from inside it with -i/--ide PATH")
			return 2
		}
		o.idePath = p
	}
	if o.idePath != "" {
		it, err = ide.Load(o.idePath)
		if err != nil {
			fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
			return 3
		}
	} else {
		it, note, err = ide.Guess(root, ide.Discover(ide.DefaultGlobs()))
		if err != nil {
			fmt.Fprintf(stderr, "ij-inspect: %v\n%s\n", err, remedy(err))
			return 3
		}
	}

	banner.IDE = it.Name + " " + it.Version
	if note != "" {
		banner.IDE += " (" + note + ")"
	}
	report.RenderBanner(stderr, banner, errOpts)

	sb, err := sandbox.Prepare(it, o.refresh, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
		return 3
	}
	// One sandbox serves one IDE and every project, and an IDE starts once per
	// settings directory: holding it for the length of the run is what makes a
	// second ij-inspect wait its turn instead of watching its own IDE refuse to
	// start. Deferred rather than given back the moment Inspect returns —
	// rendering costs the waiting run milliseconds, and every early return
	// between here and there would otherwise have to remember to release it.
	defer sb.Release()
	var profile, profileNote string
	if cfg.Profile != "" {
		profile = fromRoot(root, cfg.Profile)
		if _, err := os.Stat(profile); err != nil {
			fmt.Fprintf(stderr, "ij-inspect: profile: %v\n", err)
			return 2
		}
	} else if profile, profileNote, err = run.Profile(root, sb.Dir); err != nil {
		fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
		return 3
	}
	if profileNote != "" {
		fmt.Fprintf(stderr, "ij-inspect: %s\n", profileNote)
	}
	// The banner is printed before the sandbox is prepared, so its -v rows can
	// only be filled in here; the blank line closing the block waits for them.
	if o.verbosity >= 1 {
		report.Detail(stderr, errOpts, "Install", it.Home)
		report.Detail(stderr, errOpts, "Profile", profile)
		report.Detail(stderr, errOpts, "Sandbox", sb.Dir)
		report.Detail(stderr, errOpts, "Results", out)
	}
	report.Rule(stderr, errOpts)

	job := run.Job{IDE: it, Sandbox: sb, Root: root, Sub: sub, Profile: profile, Out: out}
	if err := run.Inspect(job, o.verbosity, stderr); err != nil {
		fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
		return 3
	}
	// -v puts the IDE's command line, and -vv the IDE's own output, between the
	// banner and the report; both need closing off, or the report reads as more
	// of the same. At -v0 nothing was printed since the rule above, and a second
	// rule against the first would seam nothing.
	if o.verbosity >= 1 {
		report.Rule(stderr, errOpts)
	}

	return render(out, root, cfg, outOpts, stdout, stderr)
}

// usage refuses a command line: what is wrong with it, then the line that says
// where the rules are. Every such refusal is exit 2.
func usage(stderr io.Writer, msg string) int {
	fmt.Fprintf(stderr, "ij-inspect: %s\nrun 'ij-inspect --help' for usage\n", msg)
	return 2
}

// given names the first of these flags the command line actually carried,
// spelled the way the help text spells it, or "" when it carried none. Only
// what was typed counts: a flag resting at its default was never asked for.
func given(fs *pflag.FlagSet, names ...string) string {
	for _, n := range names {
		f := fs.Lookup(n)
		if f == nil || !f.Changed {
			continue
		}
		if f.Shorthand != "" {
			return "-" + f.Shorthand + "/--" + f.Name
		}
		return "--" + f.Name
	}
	return ""
}

// remedy turns ide.Unavailable's facts into the second line of the message.
// The error itself stays free of flag names: -i/--ide, ide: and --list-ides
// are this package's vocabulary, not the discovery package's.
func remedy(err error) string {
	var u *ide.Unavailable
	if !errors.As(err, &u) || len(u.Have) == 0 {
		return "  'ij-inspect --list-ides' shows where it looked"
	}
	names := make([]string, len(u.Have))
	for i, it := range u.Have {
		names[i] = it.Name + " " + it.Version
	}
	return "  installed: " + strings.Join(names, ", ") +
		" — run one with -i/--ide PATH, or set ide: in " + config.File
}

// streamOptions decides how much formatting one stream can take. auto is the
// convention ESLint, ruff and friends follow: the stream is a terminal,
// NO_COLOR is unset, TERM is not dumb. The width is only ever asked of a
// terminal — off one there is nothing to fit output to, and truncating a pipe
// would lose data.
func streamOptions(mode string, w io.Writer) report.Options {
	f, ok := w.(*os.File)
	tty := ok && term.IsTerminal(int(f.Fd()))

	var o report.Options
	switch mode {
	case "always":
		o.Color = true
	case "auto":
		o.Color = tty && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	}
	if tty {
		if cols, _, err := term.GetSize(int(f.Fd())); err == nil {
			o.Width = cols
		}
	}
	return o
}

// configSource names the file the filtering rules came from, shortened to a
// root-relative path when it lives in the project: a run on the defaults must
// not look like a run on a config nobody wrote.
func configSource(root string, cfg config.Config) string {
	if cfg.Source == "" {
		return "built-in defaults, no " + config.File
	}
	// filepath.IsLocal, not a test for a leading parent-directory element: a
	// config sitting in a directory whose name merely begins with two dots is
	// relative to the root all the same, and a prefix test would read that name
	// as a climb out and print the whole absolute path in the banner.
	if rel, err := filepath.Rel(root, cfg.Source); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return cfg.Source
}

// fromRoot resolves a config path: absolute values as-is, relative ones
// against the project root, never the cwd nor the config file's own directory —
// a --config file shared between projects must mean the same thing in each.
func fromRoot(root, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(root, p)
}

// insideRoot reports whether p is the project root or lies below it. Both sides
// are canonical: root already is, having come through ide.FindRoot, and p is
// resolved here so that neither a ../ that climbs out and walks back in nor a
// symlink committed in the tree can present project content as something else.
// A path that cannot be resolved is judged as written — it does not exist, and
// ide.Load is about to say so.
func insideRoot(root, p string) bool {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// render parses, filters and prints the results and decides the exit code.
// --cache reuses it without an IDE run.
func render(out, root string, cfg config.Config, opts report.Options, stdout, stderr io.Writer) int {
	set, err := results.Parse(out, root)
	if err != nil {
		fmt.Fprintf(stderr, "ij-inspect: %v\n", err)
		return 3
	}
	// What the parser could not read is said out loud, before the report it is
	// missing from: a run that quietly drops half its results looks clean.
	for _, p := range set.SkippedFiles {
		fmt.Fprintf(stderr, "ij-inspect: %s: unrecognized shape — skipped, so any findings it held are missing from this report\n", p)
	}
	if n := set.SkippedEntries; n > 0 {
		fmt.Fprintf(stderr, "ij-inspect: %d result %s could not be read and %s missing from this report\n",
			n, plural(n, "entry", "entries"), plural(n, "is", "are"))
	}
	kept, dropped := filter.Apply(set, cfg)
	if n := outside(kept); n > 0 {
		// Which rules can still reach them is worth the extra clause, because the
		// answer is not "none": a pattern is matched against whatever path the
		// finding carries, so a file-name glob — matched on the last segment at
		// any depth — reaches these as readily as anything else, and so does a
		// pattern led by **/, which is how the --init template spells its vendor/
		// rule and why that rule drops an unplaceable vendor/ file all the same.
		// It is the anchored patterns, the ones written against the project's own
		// layout, that quietly stop matching, and those are the ones a reader is
		// about to go and edit.
		fmt.Fprintf(stderr, "ij-inspect: %d %s outside %s kept the path the IDE wrote — a root-anchored ignore path cannot match those; a file-name glob or a **/ pattern still can\n",
			n, plural(n, "finding", "findings"), root)
	}
	// A run whose quality tools could not start has not established that the
	// rest of the project is clean, so it does not get to say so: either verdict
	// line — the green one on a clean run, the ✖ count on a run with findings —
	// would be a claim about the whole project that the exit code below denies.
	// Findings that did survive are still worth printing; it is only the verdict
	// that is withheld, and the failures close the run in its place.
	report.Render(stdout, kept, dropped, opts, len(set.ToolFailures) == 0)
	if len(set.ToolFailures) > 0 {
		fmt.Fprintln(stderr, "external quality tool failed to start:")
		for _, tf := range set.ToolFailures {
			fmt.Fprintf(stderr, "  %d×  %s\n", tf.Count, tf.Message)
		}
		return 3
	}
	if len(kept) > 0 {
		return 1
	}
	return 0
}

// plural picks the wording a count needs. Every count in these notes is of
// something gone wrong, and one of those reads badly enough already without
// the sentence around it getting the plural wrong too.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// outside counts the reported findings the IDE did not give a path below the
// project root — the ones a root-anchored path rule cannot reach. Counted
// after filtering, not before: a finding something else already dropped is
// nobody's problem, and a warning that fires on findings the report does not
// show is noise.
func outside(fs []results.Finding) int {
	n := 0
	for _, f := range fs {
		if f.Outside {
			n++
		}
	}
	return n
}

// listIDEs prints what is installed under globs. A search that found nothing
// prints where it looked instead: the answer is the same either way — this is
// what there is — and an empty listing on its own would send the reader looking
// for the installation rather than for the directory it is not in.
func listIDEs(stdout io.Writer, globs []string) int {
	ides := ide.Discover(globs)
	if len(ides) == 0 {
		fmt.Fprintln(stdout, "no IDE installations found; searched:")
		for _, g := range globs {
			fmt.Fprintln(stdout, "  "+g)
		}
		return 0
	}
	for _, it := range ides {
		fmt.Fprintf(stdout, "%-52s %s %s  [%s]\n", it.Home, it.Name, it.Version, it.ProductCode)
	}
	return 0
}
