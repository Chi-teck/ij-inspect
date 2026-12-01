---
name: ij-inspect
description: >-
  Run JetBrains IDE inspections from the command line with ij-inspect. Use when asked to run
  inspections, check a project with the IDE's own analysis, clear IDE warnings before a commit, or
  interpret an ij-inspect report, exit code or ij-inspect.yml rule.
---

# IJ Inspect

`ij-inspect` runs a locally installed IntelliJ-platform IDE headlessly and prints its inspections as
a linter report. It sees what `go vet`, `phpstan` or `eslint` do not: dead code across the whole
project, deprecated API use, unresolved references, typos in comments and strings, schema violations.
The findings are the ones the user sees in their IDE — worth fixing rather than filtering.

Linux only. The IDE must be installed and have been started once, so the run can borrow its settings.
`ij-inspect --list-ides` says what is installed; if it lists nothing, stop and tell the user. A run
writes nothing into the project tree and does not disturb an open IDE.

Project page: <https://github.com/Chi-teck/ij-inspect>

## Running it

```sh
ij-inspect                    # whole project (root = nearest .idea above the path)
ij-inspect src/api            # one subdirectory — far faster, use it while iterating
ij-inspect --cache            # re-render the last run under the current config; no IDE, instant
ij-inspect -v                 # add install, profile, sandbox and results paths to the banner
ij-inspect --refresh-settings # after the user changed IDE settings or plugins
```

- A run takes tens of seconds to several minutes; the first one on a machine is much slower, since it
  copies the settings and builds an index. Give Bash a 600000 ms timeout and let it finish — a killed
  run leaves no `.complete` marker and `--cache` then refuses the directory.
- **`--cache` never re-analyzes.** After editing code it keeps reporting what you already fixed; it is
  for checking a config edit, nothing else.
- Runs of the same IDE share a sandbox, so a second run waits for the first to finish and says
  `waiting` on stderr meanwhile.
- Findings go to stdout, banner and notices to stderr. Capture both — the notices are what say a
  report is incomplete (`unrecognized shape — skipped`, `N result entries could not be read`,
  `N findings outside <root>`, or a note that a different inspection profile was used).

## Reading a report

```
src/a.php

  3  typo  Typo: In word 'foo'  SpellCheckingInspection

src/b.php

   7  weak-warning  Field 'x' is never used                     PhpUnused
  13  weak-warning  Function is never used.  \acme_api_install  PhpUnused

  2  PhpUnused                Unused declaration
  1  SpellCheckingInspection  Typo

✖ 3 findings (5 dropped by config)
```

Line, severity, description, the element the finding is about, inspection id; then a count per
inspection id, and what the config removed. Spelling findings show their kind (`typo`,
`grammar_error`) in the severity column and rank level with `info`, so the default
`severity: weak-warning` drops them; the example above was run at `severity: info`.

To read what an inspection means, the run exports the catalog beside its results — the report's id is
its `shortName`:

```sh
DIR=$(ij-inspect --cache -v 2>&1 | awk '/Results:/ {print $2}' | sed "s|~|$HOME|")
jq -r '.groups[].inspections[] | select(.shortName=="PhpUnused") | .displayName, .description' \
  "$DIR/.descriptions.json" | sed 's/<[^>]*>//g'
```

## Exit codes

`0` clean · `1` findings · `2` usage error or invalid config · `3` the run itself failed.

`3` outranks `1` and withholds the verdict line — never report it as clean. Either no installed IDE
can analyze this project (`--list-ides`, then `-i /opt/phpstorm` or `ide:` in the config), or an
external quality tool could not start (phpcs without php, eslint without `node_modules`). The latter
is part of the results, so `--cache` repeats it and no ignore rule reaches it: install the tool or
disable it in the profile, then run again.

## Fixing findings

**Fix only when the user asks.** Otherwise, report the findings and stop: fixing them (prose, grammar,
tables in large files) is token-heavy work that belongs in a dedicated session.

**Default to fixing the code.** A finding is a real defect until you have read the code and shown it
is not. Stop at the first rung that honestly applies:

1. **Fix the code** — delete the dead function, handle the error, replace the deprecated call. Most
   findings are this.
2. **Suppress at the site** when the inspection is right in general and wrong here. Findings come from
   the IDE, so its own comment works and never reaches the report: `//noinspection GoUnhandledErrorResult`
   in Go, `/** @noinspection PhpUnusedPrivateMethodInspection */` in PHP. Say why beside it. Grazie is
   the exception — see below.
3. **An `ignore:` rule** when the code is not the project's to fix, or an area is exempt by nature:
   generated files, vendored bundles, fixtures that repeat on purpose. Narrowest rule that works,
   always with a `reason:`. Nothing is dropped for you: a checkout whose `ij-inspect.yml` has no
   rule for `vendor/` or `node_modules/` reports them, and on a project that vendors its
   dependencies that is most of the report — the rule is missing, not the finding wrong.
4. **The inspection profile** (`.idea/inspectionProfiles/`) — only when the user asks; it changes what
   everyone's IDE shows.

Never add an ignore rule in place of reading the code, raise `severity:` to bury a class of findings,
widen a pattern past what its `reason:` covers, or call a run clean on exit 3. A finding you cannot
decide goes back to the user, not into the config.

Work by inspection id, not by file — one inspection has one fix shape. Verify with a fresh run of the
same scope; `--cache` does not verify a code fix.

### Spelling and grammar

`SpellCheckingInspection` and `GrazieInspectionRunner` read comments, strings and identifiers, so they
land on prose nothing else checks and on names no dictionary knows. They rank with `info`, so a report
shows them only under `severity: info`. Two things set them apart from the ladder above: **Grazie
ignores `//noinspection`** — the finding survives whichever id the comment names — and an `ignore:`
rule takes a whole file's prose at once. Go by the message:

- **`Typo: In word 'x'`** — a real misspelling gets fixed. An identifier the checker cannot know — a
  package, an env var, a flag, a word inside an escape sequence — goes in the project dictionary,
  `.idea/dictionaries/project.xml`, one sorted `<w>` per word. Check `.gitignore` for `.idea/` first:
  where it is ignored the dictionary is local to that machine, and the next contributor's run reports
  the same words again. Say so rather than leaving it implied.
- **A grammar or usage rule** — fix the prose; it is usually right. A missing comma before *and*
  joining two independent clauses, a compound the dictionary writes as one word, a British spelling
  in an American-spelled project.
- **`Long sentences (N words here)`** — fires at 40 words. Split the sentence in two or three and keep
  every fact. A comment trimmed to fit the rule has paid for it with the reason it existed.
- **A false positive on code read as prose** — reword, and do not reach for the dictionary. `-i` in a
  sentence is the pronoun *I*, so write `--ide`; `..` in a path example is double punctuation, so
  describe it instead ("a name that begins with two dots"). The dictionary does not reach every rule:
  a compound identifier trips *the standard spelling is 'East Asian'* whatever the dictionary holds,
  and only a rename or another wording clears it.

A sentence the checker is wrong about that no rewording saves goes back to the user with the sentence
quoted — not into an `ignore:` rule that would take every future typo in that file with it.

## ij-inspect.yml

In the project root, committed. `--init` writes a commented template. A finding is dropped when it
matches any rule; within a rule, every key present must match.

```yaml
severity: weak-warning        # error | warning | weak-warning | info — lowest still reported

ignore:
  - paths: ['**/vendor/', '**/node_modules/', '**/dist/', '**/build/', '**/third_party/', '**/*.min.js']
    reason: vendored and generated code — what --init writes, and nothing is dropped without it

  - paths: [tests/fixtures/]
    inspections: [DuplicatedCode]
    reason: fixtures repeat on purpose

  - inspections: ['Grazie*']  # globs allowed on ids
    reason: prose style is reviewed by hand

  - paths: [legacy/]
    below: warning            # stricter floor for one area; info is not allowed here
    reason: frozen code, errors and warnings only
```

Paths are root-relative, and they are not gitignore lines: a trailing `/` implies `/**` and is what
names a directory, a pattern with no `/` is a file-name glob like `*.min.js` matched at any depth
and so never a directory, everything else is anchored at the root — a leading `/` says that
redundantly. Nothing nests on its own; `**/tests/` is what reaches a nested directory. Check a rule
with `--cache` and watch the `(N dropped by config)` count — a rule that overreaches shows up there.
