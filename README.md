# IJ Inspect

Run JetBrains IDE inspections from the command line — without closing the IDE you have open.

## Install

> **Linux only.** The tool runs the installation's `bin/inspect.sh` and reads IDE settings from
> `~/.config/JetBrains`; there are no macOS or Windows builds.

Static amd64 and arm64 binaries are attached to every
[release](https://github.com/Chi-teck/ij-inspect/releases). Pick a version and unpack it onto
your `PATH`:

```sh
VER=1.0.0   # any tag from the releases page, without the leading v
BASE=https://github.com/Chi-teck/ij-inspect/releases/download

mkdir -p ~/.local/bin
curl -sL "$BASE/v$VER/ij-inspect_${VER}_linux_amd64.tar.gz" \
  | tar -xz -C ~/.local/bin ij-inspect
```

Swap `amd64` for `arm64` on ARM. The archive also carries `README.md` and `LICENSE`; naming only
`ij-inspect` leaves them behind. Checksums for every asset are in `checksums.txt` on the same
release.

To build from source instead, with Go 1.25 or newer:

```sh
go install github.com/Chi-teck/ij-inspect/cmd/ij-inspect@latest
```

That puts the binary in `$(go env GOPATH)/bin` — add it to `PATH` if it is not there already.

Either way you also need a locally installed IntelliJ-platform IDE, started at least once so
that it has written its settings for the run to borrow.

## Usage

```sh
ij-inspect                        # analyze the project you are standing in
ij-inspect app/modules/acme_api   # analyze one subdirectory of it
ij-inspect --cache                # re-apply an edited config, no IDE, instant
ij-inspect --init                 # create the config file to edit
ij-inspect --list-ides            # show detected IDE installations
```

The project root is found by walking up to a `.idea` directory. The IDE is guessed from marker
files (`go.mod` → GoLand, `composer.json` → PhpStorm, …); a marker whose product is not
installed is an error, not a run by whatever else is on the machine. `--ide` overrides both.

`ij-inspect.yml` can name the IDE too, with `ide:`, but only one installed outside the project:
the file is committed, so it may not choose the program that runs on the machine of everyone who
clones the repository. `-i/--ide`, typed per run, reaches paths inside the project as well.

## Output

Findings go to stdout, the banner and progress to stderr. On a terminal the report is colored
and fitted to the width; piped or with `NO_COLOR` set it is plain text (`--color` overrides).
The footer counts findings per inspection.

Exit codes: `0` clean, `1` findings, `2` usage error or invalid config, `3` the run itself failed
(this outranks `1`, withholding the verdict line).

Do not run ij-inspect on a checkout you would not build: the IDE runs the quality tools the
project's committed `.idea` names, such as a `vendor/bin/phpcs`.

## Configuration

`ij-inspect.yml` in the project root decides what gets reported. It is meant to be committed.
Every key is optional; `--init` writes a fully commented template. `--config PATH` reads a
different file instead.

```yaml
severity: weak-warning        # error | warning | weak-warning | info

ignore:
  - paths: ['**/vendor/', '**/node_modules/']
    reason: vendored code — nothing here is the project's to fix

  - paths: [tests/]
    inspections: [DuplicatedCode]
    reason: fixtures repeat on purpose
```

Nothing is dropped unless a rule says so: `vendor/` and `node_modules/` are reported like any
other directory until the file names them, which is why `--init` writes that first rule for you.

Spelling and grammar findings rank with `info`, so the default floor drops them; set
`severity: info` to see them.

A finding is dropped when it matches any `ignore` rule; within one rule, every key present must
match. Path patterns are root-relative, not gitignore lines: a trailing `/` implies `/**` and is
what names a directory, a pattern without any `/` is a file-name glob like `*.min.js` and matches
no directory, everything else is anchored at the project root — a leading `/` says that
redundantly. Nothing nests on its own; `**/tests/` is what reaches a nested directory.

## Agent skill

The `skill` directory holds a `SKILL.md`: how to run ij-inspect, read its report, and decide
whether a finding belongs in the code, in a suppression comment, or in an `ij-inspect.yml` rule.
Any coding agent that reads the SKILL.md format can use it.

Unpack it into whichever directory your agent scans for skills — `~/.claude/skills/ij-inspect`
for Claude Code, for example, or the project-local `.claude/skills/ij-inspect`:

```sh
DEST=~/.claude/skills/ij-inspect

mkdir -p "$DEST"
curl -sL https://github.com/Chi-teck/ij-inspect/archive/refs/heads/1.x.tar.gz \
  | tar -xz --strip-components=2 -C "$DEST" ij-inspect-1.x/skill
```

The last path element has to be `ij-inspect`, matching the `name:` in the file's front matter.

## Development

```sh
task build     # build ./ij-inspect from the working tree
task check     # gofmt check, go vet, golangci-lint, tests
```

Sandbox and inspection results live under `~/.cache/ij-inspect/`, never in the project tree.
