// Package results reads an inspect run's JSON output directory into findings.
package results

import (
	"bytes"
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Finding struct {
	File        string // project-relative when it lies below the root; see relativize
	Outside     bool   // File could not be made project-relative, so root-anchored path rules cannot match it
	Line        int
	Inspection  string // problem_class.id, or the result file's stem when absent
	Name        string // human-readable inspection name
	Severity    string // normalized: error, warning, weak-warning, info, typo, …
	Spelling    bool   // TYPO, GRAMMAR_ERROR or a Grazie STYLE_ kind — a kind, not a severity
	Description string
	Element     string // the named thing the finding is about; empty when the export has no name worth printing
	Qualified   bool   // Element is a qualified name, so it discriminates on its right
}

// ToolFailure is a finding that is really an external quality tool failing to
// start (phpcs without a php binary, …). The spec maps these to exit code 3.
type ToolFailure struct {
	Message string
	Count   int
}

type Set struct {
	Findings       []Finding
	ToolFailures   []ToolFailure
	Files          int      // result files parsed
	SkippedFiles   []string // result files of no recognized shape, skipped whole
	SkippedEntries int      // entries inside a parsed file that would not decode
}

// Rank places a normalized severity on the spec's ladder. Spelling classes sit
// at the bottom, level with info; a severity that is on neither list ranks with
// error, at the top.
//
// The top is where an unmeasured thing has to go, because of what the rank is
// read for: the severity floor, and the color the report gives what the floor
// kept. The two ways of being wrong about it are not symmetrical. A custom
// severity is a per-profile IDE feature and the platform ships names of its own
// beyond the five the ladder normalizes, so a team's own ERROR-equivalent
// severity turns up here routinely; ranked at the bottom it fell under the
// default weak-warning floor, and a finding dropped by the floor leaves no row,
// no name and nothing on stderr — only a share of the "dropped by config" count,
// which says nothing about what it took. Ranked at the top it is reported
// instead, under whatever name the IDE gave it, and the severity column then
// says plainly that this is not one of the four: enough to write an ignore rule
// against, or to ask for the ladder to grow an entry. The cost of guessing this
// way round is a severity the platform meant as minor printed as if it were
// major, which is visible and can be argued with.
//
// One ladder is the other half of that, which is why report reads this one
// rather than keeping its own. It used to keep its own, and that copy ranked an
// unknown severity at the bottom: the very finding this function had refused to
// let the floor drop then arrived on the page as the dimmest thing on it, and a
// run whose findings all carried a custom severity closed with an uncolored
// summary line instead of a red one. Two ladders agree only while someone edits
// both, and nothing says a word on the day one of them is not.
func Rank(severity string) int {
	switch severity {
	case "error":
		return 3
	case "warning":
		return 2
	case "weak-warning":
		return 1
	case "info":
		return 0
	}
	// Spelling kinds are not unknown severities: they are known ones that really
	// do belong at the bottom, and they reach here only because Parse normalizes
	// them by lowercasing rather than through the ladder. Asked of the very map
	// that classified them, undoing that lowercasing, rather than spelled out a
	// second time as literals. Two lists of the same names drift. The day
	// one grows a kind the other has not got, every finding of that kind would
	// jump from the bottom of the ladder to the top of it.
	if spelling[strings.ToUpper(severity)] {
		return 0
	}
	return 3
}

var ladder = map[string]string{
	"ERROR":        "error",
	"WARNING":      "warning",
	"WEAK WARNING": "weak-warning",
	"INFO":         "info",
	"INFORMATION":  "info",
}

// spelling is every kind the spellchecker and Grazie report in place of a
// severity: TYPO from SpellCheckerSeveritiesProvider, the rest as named in
// com.intellij.grazie.ide.TextProblemSeverities. A kind missing here is an
// unknown severity to Rank, and so goes to the top of the ladder: a style note
// passing every floor and painted as an error. The two STYLE_ names below are
// taken from the plugin rather than from an export, which none has shown yet.
var spelling = map[string]bool{
	"TYPO":             true,
	"GRAMMAR_ERROR":    true,
	"STYLE_SUGGESTION": true,
	"STYLE_WARNING":    true,
	"STYLE_ERROR":      true,
}

// toolFailure matches the two observed shapes of a quality tool failing to
// start; the env quotes are typographic in real output. A failure is the whole
// description bar a `phpcs: `-style prefix naming the tool and the exception
// class, whereas a finding that merely quotes the same words — a sniff
// objecting to the literal "Cannot run program", say — carries them inside a
// sentence. Reclassifying that one would cost the report a real finding and
// close the run on exit 3 for a tool that started perfectly well, so the
// pattern is pinned at both ends of the phrase it looks for.
//
// Pinned at the start of the whole description, not of a line. `describe` hands
// over one line whatever shape it read, so today the two anchors agree on every
// description this sees; `\A` is the one that goes on being right if they ever
// stop, since a description that reached here unflattened must not get one
// chance per sentence to head a failure. Pinned on the right by what the
// emitters actually write. ProcessBuilder always quotes the program it could
// not run, and the exception is a fully qualified Java class, so only a dotted
// package may precede it and no word character may follow. Unpinned, "Cannot
// run programming constructs" and "MyProcessNotCreatedExceptionHandler is
// unused" both read as failures.
//
// The env arm reads a message the child process wrote, so it is English and
// GNU coreutils only: under another locale, or on a busybox image with its own
// wording, a tool that cannot start goes unrecognized and its entries are
// reported as the warnings the IDE called them — noisy, and the exit code says
// 1 where it should say 3, but nothing is hidden. Guessing at wordings we have
// never seen would trade that for the silent direction of the same mistake.
var toolFailure = regexp.MustCompile(`\A\s*([^\s:]{1,64}: )*((\w+\.)*ProcessNotCreatedException\b|Cannot run program "|env: ['‘][^'’]{1,120}['’]: No such file or directory)`)

type problem struct {
	File         string `json:"file"`
	Line         int    `json:"line"`
	Description  string `json:"description"`
	ProblemClass struct {
		Name     string `json:"name"`
		ID       string `json:"id"`
		Severity string `json:"severity"`
	} `json:"problem_class"`
	EntryPoint         entryPoint `json:"entry_point"`
	HighlightedElement string     `json:"highlighted_element"`
	// Where that highlight starts inside the line, and how far it runs. Nothing
	// measures either one — they are read only so that two findings on one line
	// can be told apart — so they are kept as the raw JSON the export wrote
	// rather than decoded as numbers. A strict int would cost the whole record
	// were a coordinate ever written another way, and losing a finding is the
	// more expensive of the two failures by far.
	Offset json.RawMessage `json:"offset"`
	Length json.RawMessage `json:"length"`
}

// entryPoint is the declaration a finding sits in. TYPE is "file" — and FQNAME
// then a repeat of the file's URL — for every inspection that does not resolve
// to a symbol, which is most of them.
type entryPoint struct {
	Type   string `json:"TYPE"`
	FQName string `json:"FQNAME"`
}

// duplicate is what Parse collapses on: the finding as the report will show
// it, plus the coordinates of the highlight inside its line. Finding does not
// carry those, since no report prints a column, and without them two typos in
// `$teh = $teh + 1;` agree in every field there is — same file, same line, same
// word highlighted, same description — so the second would read as a copy of
// the first and be dropped. Every per-token sniff that can fire twice on one
// line sits in that position.
//
// The coordinates are the only thing here the report does not print, and that
// is deliberate: what the key holds beyond them decides what counts as two
// findings, so a field nothing reads still gets a vote. Finding used to carry
// the export's module and language for no reader at all. Two entries differing
// in one of those — the same file reached through two content roots — were kept
// apart only to be printed as the same row twice. A key wider than the report
// can only produce rows the reader cannot tell apart.
type duplicate struct {
	Finding
	offset, length string
}

// maxElement is how wide a name may be before it stops naming and starts
// smearing. The IDE already stops at 100 characters, so the cap bites only on
// fully qualified names and on source text from minified files.
const maxElement = 60

// preamble is what a file-level finding highlights when it has nothing else to
// point at: the opening tag names the file, not the finding. Only at line 1, so
// that a tag flagged further down — where it really is the subject — survives.
// PHP-specific, and a wart; extend it when another language turns up with its
// own preamble rather than inventing a predicate for it. A bare `<?` needs no
// entry: it never gets this far, being punctuation.
var preamble = map[string]bool{"<?php": true}

// whitespace is everything that has to become a space before a description or
// an element can be printed as one cell of an aligned row. Unicode-aware
// because the descriptions that come as HTML come with &nbsp; in them, and a
// non-breaking space is a space to a terminal.
//
// Control characters are in the class for a harder reason than tidiness. A
// report row is a line of columns padded to a width that was measured off the
// text, and every one of these measures nothing and then prints as movement: a
// newline ends the row halfway through it and starts the rest of the
// description in column one, a carriage return draws what follows over the
// row's own beginning, a tab jumps to the next tab stop, and an escape takes
// the bytes after it for a control sequence and the report's colors with them.
// One such character in one description and that file's whole table is out of
// true — and the description it came in is the one thing the reader needed to
// read. The line separators of \p{Z} join them because a terminal prints those
// as nothing at all, which is a hole in a word rather than in a table but is
// still not the text the IDE meant.
//
// NUL is the one control character held back, since `mark` is a NUL and the
// substitutions below must be able to find their own marks again after this
// one has run. It costs a row nothing to leave in: a terminal prints it as
// nothing and it is measured as nothing, which for once agree.
var whitespace = regexp.MustCompile(`[\s\p{Z}\x01-\x1f\x7f-\x9f]+`)

// tags are the HTML some inspections write their description in — they are
// composing a tooltip, not a line of a report, and the styled spans of a code
// sample survive the trip through the JSON export. A list rather than a
// pattern because a description is also allowed to contain a literal `<T>` or
// `<value>`, and text is not markup for being pointy.
//
// Split in two because the halves flatten differently. A dropped tag wraps a
// fragment of a sentence that already carries its own spaces, so on one line it
// is worth nothing and goes. A space in its place would be worse than nothing,
// since `<code>` sits inside words as often as around them. A spaced tag is
// the only thing standing between the text before it and the text after,
// and dropping it runs the two together: "<p>Field 'x' is never used.</p><p>
// Consider removing it.</p>" came out as "…never used.Consider removing it.",
// and a table's cells came out as one word per row. Every name is on one list
// only — overlapping lists drift, and a tag on both would be answered by
// whichever substitution happened to run first.
const (
	dropped = `html|body|b|i|u|em|strong|small|big|font|nobr|code|pre|span|a`
	spaced  = `p|div|hr|ul|ol|dl|dt|dd|table|tr|td|th|h[1-6]`
	tags    = dropped + `|` + spaced + `|br|li`
)

// mark stands in for the separator `</li>` leaves behind, until every other
// substitution is done with. The last item of a list closes with nothing after
// it, so that one separator has to be trimmed back off — and trimming a
// semicolon off the end of finished text takes it from "Statement should end
// with <code>;</code>" too, which is the one character that finding is about.
// A mark is unmistakably ours, so the trim cannot reach text; the cost is that
// a description holding a literal NUL — which the export would have had to
// write as an escape, and which a terminal shows as nothing anyway — gains a
// semicolon it never had.
const mark = "\x00"

var (
	markup = regexp.MustCompile(`(?i)</?(` + tags + `)(\s[^>]*)?/?>`)
	// closed is what tells markup from source text that happens to be pointy:
	// a tooltip closes its tags, and the `a<b>c` of a minified file never does.
	closed = regexp.MustCompile(`(?i)</(` + tags + `)>|<br\s*/?>`)
	// item, br and blocks are the tags whose place is kept when the rest are
	// dropped: the alternatives an inspection lists are a sentence with
	// semicolons once they are one line, a line break inside a code sample is
	// at least a space — without it "{<br>foo" would close up into "{foo" —
	// and a block-level tag is at least a space for the same reason.
	item   = regexp.MustCompile(`(?i)</li>`)
	br     = regexp.MustCompile(`(?i)<br\s*/?>`)
	blocks = regexp.MustCompile(`(?i)</?(` + spaced + `)(\s[^>]*)?/?>`)
	// separator turns the marks back into the punctuation they stand for, and
	// swallows the surrounding spacing: a list written across several lines
	// leaves whitespace either side of every `</li>`, and "x ; y" is not how a
	// sentence is punctuated.
	separator = regexp.MustCompile(` ?` + mark + `[` + mark + ` ]*`)
)

// describe flattens a description written for a tooltip into one line of text.
// Descriptions without markup keep the wording the IDE gave them word for word:
// text is allowed its own pointy brackets, and only a description that is
// already HTML can afford to have its tags read and thrown away.
//
// What no description keeps is its layout. A plain description arrives with its
// newlines and tabs in it: inspections that list one alternative per line write
// no markup at all. One line of the report is one row of the table. A
// description that spans two lines therefore spans two rows, and leaves the
// padding of every column it was measured into standing in the wrong place.
// Whatever reflowing costs a plain description, it is less than that — and it
// is what lets everything downstream, the report's cells and the tool-failure
// list alike, take `Finding.Description` for the one line it is called.
func describe(s string) string {
	if !closed.MatchString(s) {
		return strings.TrimSpace(whitespace.ReplaceAllString(s, " "))
	}
	// In this order, since markup matches all of these too and would otherwise
	// take them first, leaving nothing where a separator belongs.
	s = item.ReplaceAllString(s, mark)
	s = br.ReplaceAllString(s, " ")
	s = blocks.ReplaceAllString(s, " ")
	s = markup.ReplaceAllString(s, "")
	s = whitespace.ReplaceAllString(html.UnescapeString(s), " ")
	// Trimmed before the marks become text, so that only what this function
	// inserted can be trimmed. Whitespace is a single space by now, whatever it
	// started as, which is what makes a cutset of the two safe here.
	return separator.ReplaceAllString(strings.Trim(s, mark+" "), "; ")
}

// element names the thing a finding is about, or returns "" when the export
// carries nothing worth printing next to the description. The second result
// says the name is qualified — which end of it discriminates, and so which end
// a report squeezed for width may cut.
//
// entry_point.FQNAME is the clean identifier, but it holds a symbol only when
// TYPE is not "file"; otherwise it repeats the file URL and the discriminator
// is highlighted_element, which every record carries.
func element(p problem) (string, bool) {
	s, qualified := p.HighlightedElement, false
	if t := p.EntryPoint.Type; t != "" && t != "file" && !strings.HasPrefix(p.EntryPoint.FQName, "file://") {
		s, qualified = p.EntryPoint.FQName, true
	}
	// Collapsed before it is trimmed, not after: the class collapses control
	// characters as well as spaces, and TrimSpace does not know about those. A
	// highlight that began with one would otherwise keep the space it collapsed
	// to and hang the whole element column one place to the right.
	s = strings.TrimSpace(whitespace.ReplaceAllString(s, " "))
	switch {
	case s == "":
		return "", false
	case p.Line == 1 && preamble[s]:
		return "", false
	// Punctuation alone names nothing: this is what keeps a bare "," off every
	// CommaExpressionJS row in a bundled file.
	case !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }):
		return "", false
	// Most inspections quote the element inside the description already —
	// "Typo: In word 'foo'", "Field 'x' is never used". Repeating it earns
	// nothing.
	case strings.Contains(strings.ToLower(p.Description), strings.ToLower(s)):
		return "", false
	}
	if n := utf8.RuneCountInString(s); n > maxElement {
		r := []rune(s)
		// A qualified name discriminates on the right (…\HttpSubscriber
		// onKernelResponse); source text reads from the left.
		if qualified {
			return "…" + string(r[n-maxElement+1:]), true
		}
		return string(r[:maxElement-1]) + "…", false
	}
	return s, qualified
}

// Parse reads every *.json result file in dir except .descriptions.json.
// Two shapes exist in the wild: {"problems": [...]} and a bare list. An object
// with no problems key, or a null one, is a file the IDE had nothing to say
// about — an empty list, not an error.
//
// What is neither shape — a file an IDE killed mid-write left half-finished, or
// one holding nothing but `null` — is skipped rather than failed on: the healthy
// files beside it hold the run's real findings, and under --cache no rerun is
// coming to replace them. Entries that are not objects
// (DuplicatedCode_aggregate.json nests location lists) are skipped too — the
// non-aggregate file carries the same findings properly.
// Both kinds of skip are counted in the Set, since a finding quietly missing
// from a report is worse than one the report says is missing.
func Parse(dir, projectRoot string) (Set, error) {
	// Listed rather than globbed: dir carries the scope in its name, and a scope
	// like app/[slug] would be a character class matching nothing.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Set{}, err
	}
	var s Set
	failures := map[string]int{}
	var order []string
	// A scoped run sometimes writes the very same finding two or three times —
	// byte-identical entries, the same problem appended per analysis pass. An
	// entry that repeats one already read, coordinates and all, carries
	// nothing, so it is collapsed; anything that differs stays, being a finding
	// in its own right.
	//
	// The window is the whole directory rather than one result file: a finding
	// names its own file and inspection, so two entries in different result
	// files can only meet here by being the same finding exported twice — a
	// duplicate wherever it was written.
	seen := map[duplicate]bool{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") || e.Name() == ".descriptions.json" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			return Set{}, err
		}
		// A document that is nothing but `null` is neither shape and decodes as
		// both: a JSON null leaves a struct untouched and a slice nil, and
		// reports success either way. The switch below takes a clean decode for
		// proof of shape, so left to it this file would pass for one the IDE had
		// nothing to say about. It would be counted among those parsed, the whole
		// of what its inspection found missing from the report and nothing on
		// stderr to say so. Every other value that is neither shape fails both
		// decodes and reaches the skip on its own; this one has to be named.
		// Trimmed by the wider Unicode notion of space than JSON's four
		// characters, which only means a document that is invalid anyway is
		// skipped here rather than below.
		if string(bytes.TrimSpace(raw)) == "null" {
			s.SkippedFiles = append(s.SkippedFiles, path)
			continue
		}
		var wrapped struct {
			Problems []json.RawMessage `json:"problems"`
		}
		var entries []json.RawMessage
		switch {
		case json.Unmarshal(raw, &wrapped) == nil:
			entries = wrapped.Problems // nil for a clean file, and it iterates fine
		case json.Unmarshal(raw, &entries) == nil: // the bare-list shape, read as-is
		default:
			s.SkippedFiles = append(s.SkippedFiles, path)
			continue
		}
		s.Files++
		stem := strings.TrimSuffix(filepath.Base(path), ".json")
		for _, entry := range entries {
			var p problem
			if err := json.Unmarshal(entry, &p); err != nil {
				// A list here is the aggregate export's location group, which
				// is expected and says nothing the non-aggregate file does not.
				// Anything else was meant to be a finding — one field of a
				// shape this does not know is enough to lose the whole record —
				// so it is counted rather than passed over in silence.
				var group []json.RawMessage
				if json.Unmarshal(entry, &group) != nil {
					s.SkippedEntries++
				}
				continue
			}
			// Before anything reads it: the description is the finding as far
			// as the rest of the program is concerned, and the element that
			// sits beside it is chosen by what the description already says.
			p.Description = describe(p.Description)
			if toolFailure.MatchString(p.Description) {
				if failures[p.Description] == 0 {
					order = append(order, p.Description)
				}
				failures[p.Description]++
				continue
			}
			file, rooted := relativize(p.File, projectRoot)
			f := Finding{
				File:        file,
				Outside:     !rooted,
				Line:        p.Line,
				Inspection:  p.ProblemClass.ID,
				Name:        p.ProblemClass.Name,
				Description: p.Description,
			}
			f.Element, f.Qualified = element(p)
			if f.Inspection == "" {
				f.Inspection = stem
			}
			raw := p.ProblemClass.Severity
			if f.Severity = ladder[raw]; f.Severity == "" {
				f.Severity = strings.ToLower(raw)
				f.Spelling = spelling[raw]
			}
			d := duplicate{f, string(p.Offset), string(p.Length)}
			if seen[d] {
				continue
			}
			seen[d] = true
			s.Findings = append(s.Findings, f)
		}
	}
	for _, msg := range order {
		s.ToolFailures = append(s.ToolFailures, ToolFailure{Message: msg, Count: failures[msg]})
	}
	return s, nil
}

// relativize turns a finding's file into a path below the project root, and
// says whether it managed. It cannot place two kinds of path: another IDE
// macro such as $USER_HOME$, and a file the IDE reached outside the tree
// because a directory in it is a symlink elsewhere. Both are handed back
// verbatim, since a wrong guess would be worse than a long path. The second
// result is what lets the caller say so: every ignore path is anchored at the
// root, so an unplaced path quietly stops matching `vendor/` while
// `**/*.min.js` still matches it.
//
// $PROJECT_DIR$ itself places a path only when what follows it stays below the
// root. A content root above the project comes out as $PROJECT_DIR$/../lib/x.php,
// and cutting the macro off that would pass ../lib/x.php for a project file: no
// anchored rule can match it, and the warning that says so would never fire.
// Unlike $USER_HOME$, this macro resolves without guessing, so such a path is
// joined onto the root and judged as the absolute path it is — which also lets
// one that climbs out and walks back in count as inside.
func relativize(file, projectRoot string) (string, bool) {
	file = strings.TrimPrefix(file, "file://")
	if rest, ok := strings.CutPrefix(file, "$PROJECT_DIR$/"); ok {
		if filepath.IsLocal(rest) {
			return rest, true
		}
		file = filepath.Join(projectRoot, rest)
	}
	// filepath.IsLocal, not a test for a leading parent-directory element: a
	// project holding a directory whose name merely begins with two dots gets a
	// perfectly ordinary relative path back from filepath.Rel, and a prefix test
	// would read that name as a climb out of the tree. Every finding in that
	// directory would then keep its absolute path and be counted as unplaceable,
	// which is exactly the state in which no root-anchored ignore rule can reach
	// it. IsLocal answers the question actually being asked — does this path,
	// joined onto the root, stay under the root — and still accepts "." for a
	// finding reported against the project directory itself.
	if rel, err := filepath.Rel(projectRoot, file); err == nil && filepath.IsAbs(file) && filepath.IsLocal(rel) {
		return rel, true
	}
	return file, false
}
