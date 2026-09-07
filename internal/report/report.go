// Package report renders a run for humans: a banner of right-aligned labels
// naming what was analyzed and with what, then the kept findings in the shape
// of ESLint's "stylish" formatter — grouped by file, metadata dimmed,
// severities colored, a bold summary. Color marks classification only;
// messages stay plain so the eye lands on them.
package report

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/mattn/go-runewidth"

	"github.com/Chi-teck/ij-inspect/internal/results"
)

// Options describes the stream being written to. The zero value is plain text
// of unlimited width, which is what a pipe or a file wants.
type Options struct {
	Color bool
	Width int // terminal columns; 0 when the stream is not a terminal
}

// The widths a narrow terminal negotiates over, and the floors it may not
// negotiate past. Which column gives way when a row will not fit, and why it is
// that one, is the policy `file` applies and states in full.
const (
	// minElem is the narrowest an element may be before the column is dropped
	// instead — \Drupal\gds_mai… says nothing that a blank does not.
	minElem = 16
	// minMsg is where a message stops being a sentence and starts being a
	// stub — about four words. A row cut below it gives up its inspection id,
	// which the footer names anyway, rather than the message, which nothing
	// else does.
	minMsg = 24
	// minStub is the floor beneath minMsg, and under every column a narrow
	// terminal cuts rather than drops: a word and the ellipsis that says the
	// rest was cut. Fitting stops there instead of going on down to nothing,
	// because past it a row has nothing left to trade — a line number and a
	// severity beside a blank name a place without saying what is wrong
	// there, and a count beside a blank names no rule at all. What is left of
	// the squeeze goes past the margin, where the reader can see it and widen
	// out of it, rather than into the column the row is for. The floor is
	// also what keeps a cut column inside the budget it was given: under a
	// CJK locale the ellipsis alone is two columns wide, so a column of one
	// or two was already spilling by the width of its own cut mark.
	minStub = 8
)

// palette holds the ANSI sequences a render uses; the zero value renders
// plain text. Codes concatenate, so bold+red is a valid style.
type palette struct {
	reset, bold, dim, header                             string
	red, yellow, green, cyan, magenta, blue, white, gray string
}

var ansi = palette{
	reset:   "\x1b[0m",
	bold:    "\x1b[1m",
	dim:     "\x1b[2m",
	header:  "\x1b[1;4m", // bold underline, for file paths
	red:     "\x1b[31m",
	yellow:  "\x1b[33m",
	green:   "\x1b[32m",
	cyan:    "\x1b[36m",
	magenta: "\x1b[35m",
	// Bright blue is the one color the severity ladder does not spend, which
	// is why the banner's keys get it: nothing there means "warning". Bright
	// rather than plain, which some themes render nearly black on black.
	blue: "\x1b[94m",
	// Bright white, so it reads as emphasis against a theme's default
	// foreground rather than matching it the way plain white would.
	white: "\x1b[97m",
	// Bright black is every theme's gray slot: the one color that reads as
	// furniture rather than content, which is what a rule is. Dim would do it
	// on this terminal and wash out to invisible on the next, since dim is the
	// foreground the theme already chose, only weaker.
	gray: "\x1b[90m",
}

// colors is the palette a stream gets. The zero palette paints nothing, so a
// stream that cannot take color runs the same code as one that can rather than
// a plain-text branch beside it — every paint on it is the identity, and there
// is no second rendering to keep in step with the first.
func colors(o Options) palette {
	if !o.Color {
		return palette{}
	}
	return ansi
}

// paint wraps s in code. Painting an empty string yields an empty string: an
// omitted fragment must not leave a bare set-and-reset pair behind.
func (p palette) paint(code, s string) string {
	if code == "" || s == "" {
		return s
	}
	return code + s + p.reset
}

// severity maps a finding onto the shared color language of linters: red for
// errors, yellow for warnings, cyan for weak warnings, dim for info. Spelling
// kinds (typo, grammar_error, …) sit outside the ladder and get magenta.
//
// Everything else is a severity a project's own inspection profile defined, and
// it is painted as an error because that is where results.Rank puts it: the
// floor keeps such a finding on the grounds that it may well be one, and the
// report has no business second-guessing that in the color it draws. Left
// uncolored, as it was, the finding the floor had just fought to keep was the
// one row on the page nothing marked. What it is really called is in the
// severity column beside the color, unchanged, so the guess and the fact are
// both on the row and the reader can see which is which.
func (p palette) severity(f results.Finding) string {
	if f.Spelling {
		return p.magenta
	}
	switch f.Severity {
	case "error":
		return p.red
	case "warning":
		return p.yellow
	case "weak-warning":
		return p.cyan
	case "info":
		return p.dim
	}
	return p.red
}

// Render writes findings grouped by file, sorted by file then line, followed
// by a per-inspection count and a summary line colored by the worst severity
// present. Columns align per file; the severity column shows a spelling
// finding's kind (typo, grammar_error, …). It closes with a blank line, the
// way the banner opens with one, so the block stands clear of the shell prompt
// on either side.
//
// verdict says whether that summary line may be printed at all, and it is the
// one thing here the caller knows and this package does not. The line is a
// claim about the whole project — "✖ 4 findings" reads as "these four are what
// there is to find" — and a run whose external quality tools could not start
// has established nothing of the sort, so it exits 3 and passes false. What it
// did find still goes out, rows and per-inspection footer alike: those findings
// are real, and it is only the count standing for all of them that the run has
// not earned. With no findings and no verdict to pass on them there is nothing
// left to write and Render writes nothing, the green line having been the whole
// of an empty report.
func Render(w io.Writer, kept []results.Finding, dropped int, o Options, verdict bool) {
	p := colors(o)
	if len(kept) == 0 {
		if verdict {
			fmt.Fprintln(w, p.paint(p.bold+p.green, "✔ "+total(0))+p.paint(p.dim, note(dropped)))
			fmt.Fprintln(w)
		}
		return
	}
	fs := append([]results.Finding(nil), kept...)
	sort.Slice(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Inspection != b.Inspection {
			return a.Inspection < b.Inspection
		}
		if a.Description != b.Description {
			return a.Description < b.Description
		}
		// sort.Slice is not stable, so rows that differ only in the element they
		// name would otherwise swap places between runs of the same results —
		// and comparing two reports is half the point of naming them.
		return a.Element < b.Element
	})

	for start := 0; start < len(fs); {
		end := start + 1
		for end < len(fs) && fs[end].File == fs[start].File {
			end++
		}
		if start > 0 {
			fmt.Fprintln(w)
		}
		file(w, p, o.Width, fs[start:end])
		start = end
	}

	Rule(w, o)
	// worst carries the color of the row: an inspection that fired once as an
	// error and twice as a hint is an error inspection. Ordered by results.Rank,
	// the same ladder the floor filtered these findings with, so that a row
	// cannot call minor what the filter kept for being major.
	type row struct {
		n        int
		id, name string
		worst    results.Finding
	}
	counts := map[string]*row{}
	for _, f := range fs {
		r := counts[f.Inspection]
		switch {
		case r == nil:
			r = &row{id: f.Inspection, name: f.Name, worst: f}
			counts[f.Inspection] = r
		case results.Rank(f.Severity) > results.Rank(r.worst.Severity):
			r.worst = f
		}
		r.n++
	}
	rows := make([]*row, 0, len(counts))
	for _, r := range counts {
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].n != rows[j].n {
			return rows[i].n > rows[j].n
		}
		return rows[i].id < rows[j].id
	})
	// The count column is as wide as the widest count, not a fixed five: a
	// handful of findings should not sit four columns adrift of the margin.
	nW, idW, nameW := 0, 0, 0
	for _, r := range rows {
		nW = max(nW, len(strconv.Itoa(r.n)))
		idW = max(idW, len(r.id))
		nameW = max(nameW, runewidth.StringWidth(r.name))
	}
	// Here the id is the subject and the name is the gloss beside it, so the
	// footer cuts the opposite way to the rows above: what gives is the name.
	// The id gives only after the name is gone and only down to minStub,
	// because it has to give something: left whole at every width, a
	// 38-column rule name wrapped a 40-column terminal into the wall of text
	// the fitting exists to prevent, and the name it had already dropped
	// bought nothing.
	if o.Width > 0 {
		idW = min(idW, max(o.Width-nW-4, minStub))
		nameW = min(nameW, max(o.Width-nW-idW-6, 0))
	}
	for _, r := range rows {
		// The inspection is the row's subject, so it carries the color; the
		// count stays the neutral the per-file rows use for their own columns.
		// Every severity has one — the unrecognized ones are painted as errors
		// rather than left bare — so there is no unpainted row to fall back for.
		id := p.severity(r.worst)
		name := ""
		if nameW > 0 {
			name = runewidth.Truncate(r.name, nameW, "…")
		}
		line(w, fmt.Sprintf("  %s  %s  %s",
			p.paint(p.bold, fmt.Sprintf("%*d", nW, r.n)),
			p.paint(id, pad(runewidth.Truncate(r.id, idW, "…"), idW)),
			name))
	}

	// Printed whether or not the verdict follows it: it is what closes the block
	// off from whatever the shell prints next, and a withheld verdict must not
	// leave the last footer row butted against the prompt.
	fmt.Fprintln(w)
	if !verdict {
		return
	}
	// The summary takes the color of the worst thing under it, by the ladder the
	// floor filtered on: red at error level — where a severity the ladder does
	// not know sits too, so a project's own ERROR-equivalent closes the run in
	// the color it was kept for — yellow at warning, and bare bold below that,
	// since a page of hints is not an alarm and should not read as one.
	worst := 0
	for _, f := range fs {
		worst = max(worst, results.Rank(f.Severity))
	}
	sum := p.bold
	switch {
	case worst >= results.Rank("error"):
		sum += p.red
	case worst >= results.Rank("warning"):
		sum += p.yellow
	}
	fmt.Fprintln(w, p.paint(sum, "✖ "+total(len(fs)))+p.paint(p.dim, note(dropped)))
	fmt.Fprintln(w)
}

// file prints one file's findings: a header line, then aligned rows of line
// number, severity, description, the named element and inspection id. Widths
// are computed per file, ESLint-style, so one long message elsewhere cannot
// stretch every row — and a file whose findings name nothing renders exactly as
// it did before the element column existed.
//
// On a terminal the row is fitted to the width instead of being left to wrap,
// which is what turned a long report into a wall. What gives way is decided by
// what a cut costs: the message is prose and reads through a cut, so it is the
// only column ever cut; a name cut to a stub names nothing, so the element
// lives on what the message leaves over and the id is dropped when it costs
// more than the message it leaves. What is never cut away is the message
// itself: past minStub the row spills rather than shrinks. Piping keeps every
// column whole, since a pipe wants the data rather than the picture.
func file(w io.Writer, p palette, width int, fs []results.Finding) {
	fmt.Fprintln(w, p.paint(p.header, fs[0].File))
	fmt.Fprintln(w)
	lineW, sevW, descW, elemW, idW := 0, 0, 0, 0, 0
	for _, f := range fs {
		lineW = max(lineW, len(strconv.Itoa(f.Line)))
		sevW = max(sevW, len(f.Severity))
		descW = max(descW, runewidth.StringWidth(f.Description))
		elemW = max(elemW, runewidth.StringWidth(f.Element))
		idW = max(idW, len(f.Inspection))
	}
	if width > 0 {
		// What the description has to live in, once the fixed columns, the id
		// and the four separators around them are spent.
		room := width - lineW - sevW - idW - 8
		// A long id — PhpMultipleClassDeclarationsInspection is 38 columns —
		// can leave no message worth reading, and half a terminal is too much
		// to spend on the name of a rule. It goes when it costs more than the
		// message it leaves: a short id is never worth dropping, whatever the
		// width, because dropping it buys almost nothing.
		if need := min(descW, minMsg); room < need && idW+2 > room {
			idW = 0
			room = width - lineW - sevW - 6
		}
		// The element is a hint beside the message, so it lives on what the
		// message does not want — and on less than minElem it is dropped
		// rather than cut to a stub. A message is never spent on a hint.
		if fit := room - 2 - descW; elemW > 0 && fit >= minElem {
			elemW = min(elemW, fit)
			room -= elemW + 2
		} else {
			elemW = 0
		}
		// The message takes what is left over, down to minStub and no
		// further. It used to take whatever room came out at, which on a
		// terminal too narrow for the fixed columns was nothing at all: the
		// column vanished and the rows read "  123  weak-warning", complete
		// enough to look deliberate and silent about every finding they
		// counted.
		descW = min(descW, max(room, minStub))
	}
	for _, f := range fs {
		// Both text columns are measured in display columns, not runes: they are
		// where non-ASCII (typographic quotes, identifiers in any script)
		// actually occurs, and a wide rune eats two.
		cols := []string{
			p.paint(p.dim, fmt.Sprintf("%*d", lineW, f.Line)),
			p.paint(p.severity(f), fmt.Sprintf("%-*s", sevW, f.Severity)),
		}
		if descW > 0 {
			cols = append(cols, pad(runewidth.Truncate(f.Description, descW, "…"), descW))
		}
		if elemW > 0 {
			cols = append(cols, pad(clip(f.Element, elemW, f.Qualified), elemW))
		}
		if idW > 0 {
			cols = append(cols, p.paint(p.dim, f.Inspection))
		}
		line(w, "  "+strings.Join(cols, "  "))
	}
}

// clip fits an element to w columns from whichever end is the noise. A
// qualified name discriminates on its right — …\VO\Beneficiary::MAX_LENGTH
// says what \Drupal\gds_mai… does not — so it loses its head; source text
// reads from the left and loses its tail.
func clip(s string, w int, qualified bool) string {
	if qualified {
		return runewidth.TruncatePrefix(s, w, "…")
	}
	return runewidth.Truncate(s, w, "…")
}

// pad right-fills s to w display columns.
func pad(s string, w int) string {
	if n := w - runewidth.StringWidth(s); n > 0 {
		return s + strings.Repeat(" ", n)
	}
	return s
}

// line trims the padding a trailing empty column leaves behind.
func line(w io.Writer, s string) {
	fmt.Fprintln(w, strings.TrimRight(s, " "))
}

func total(n int) string {
	switch {
	case n == 1:
		return "1 finding"
	case n > 1:
		return fmt.Sprintf("%d findings", n)
	}
	return "no findings"
}

// note is what the config took away, dimmed and kept outside the summary's
// own color: it qualifies the count without competing with it.
func note(dropped int) string {
	if dropped == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d dropped by config)", dropped)
}
