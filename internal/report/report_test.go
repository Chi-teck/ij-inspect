package report

import (
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"

	"github.com/Chi-teck/ij-inspect/internal/results"
)

func fixtures() []results.Finding {
	return []results.Finding{
		{File: "src/b.php", Line: 7, Inspection: "PhpUnused", Name: "Unused declaration", Severity: "weak-warning", Description: "Field 'x' is never used"},
		{File: "src/b.php", Line: 13, Inspection: "PhpUnused", Name: "Unused declaration", Severity: "weak-warning", Description: "Function is never used.", Element: `\acme_api_install`},
		{File: "src/a.php", Line: 102, Inspection: "DuplicatedCode", Name: "Duplicated code fragment", Severity: "weak-warning", Description: "Duplicate code: lines 102-108"},
		{File: "src/a.php", Line: 3, Inspection: "SpellCheckingInspection", Name: "Typo", Severity: "typo", Spelling: true, Description: "Typo: In word 'foo'"},
		{File: "src/a.php", Line: 102, Inspection: "PhpDeprecation", Name: "Deprecated", Severity: "warning", Description: "DateTime is deprecated"},
	}
}

// update rewrites the golden files from the current output. report_color.golden
// is raw ANSI, so a hand edit means retyping escape sequences by eye and getting
// them right unaided. What the flag costs in exchange is that an unread diff can
// pass for a fix, which is why it only ever writes: the change still has to be
// read in `git diff` before it is committed.
var update = flag.Bool("update", false, "rewrite the golden files in testdata/ from the current output")

func TestRenderGolden(t *testing.T) {
	for name, color := range map[string]bool{"report.golden": false, "report_color.golden": true} {
		var b strings.Builder
		Render(&b, fixtures(), 5, Options{Color: color}, true)
		if *update {
			if err := os.WriteFile("testdata/"+name, []byte(b.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		golden, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if b.String() != string(golden) {
			t.Errorf("report differs from %s:\n--- got ---\n%s--- want ---\n%s", name, b.String(), golden)
		}
	}
}

func TestRenderEmpty(t *testing.T) {
	var b strings.Builder
	Render(&b, nil, 5, Options{}, true)
	if got := b.String(); got != "✔ no findings (5 dropped by config)\n\n" {
		t.Errorf("got %q", got)
	}
	b.Reset()
	Render(&b, nil, 0, Options{}, true)
	if got := b.String(); got != "✔ no findings\n\n" {
		t.Errorf("got %q", got)
	}
	b.Reset()
	Render(&b, nil, 0, Options{Color: true}, true)
	if got := b.String(); got != "\x1b[1m\x1b[32m✔ no findings\x1b[0m\n\n" {
		t.Errorf("got %q", got)
	}
}

// The verdict is a claim about the whole project, so a caller that cannot make
// that claim — a run whose external quality tools failed to start, which exits
// 3 — asks for the report without it. Both lines go: "✖ 5 findings" says these
// five are what there is to find just as surely as "✔ no findings" says there
// is nothing, and it was the ✖ line that kept being printed while the help text
// and the README promised it withheld.
func TestRenderWithheldVerdict(t *testing.T) {
	var b strings.Builder
	Render(&b, fixtures(), 5, Options{}, false)
	got := b.String()
	if strings.Contains(got, "✖") || strings.Contains(got, "5 findings") {
		t.Errorf("the verdict survived a run that may not pass one:\n%s", got)
	}
	// Everything the run did find is still there: the rows, and the footer that
	// counts them per inspection.
	for _, want := range []string{"src/a.php", "Duplicate code: lines 102-108", "  2  PhpUnused"} {
		if !strings.Contains(got, want) {
			t.Errorf("the report lost %q:\n%s", want, got)
		}
	}
	// And it still closes with exactly one blank line, so the failures the
	// caller prints next do not butt against the last footer row.
	if !strings.HasSuffix(got, "Typo\n\n") {
		t.Errorf("the block does not close with one blank line: %q", got[max(len(got)-40, 0):])
	}

	// Nothing found and no verdict to pass on it is an empty report, and the
	// verdict line was the whole of one.
	b.Reset()
	Render(&b, nil, 5, Options{}, false)
	if got := b.String(); got != "" {
		t.Errorf("got %q, want nothing at all", got)
	}
}

// A footer row is colored by the worst finding under its inspection, not by
// the first one the sort happens to reach — and the color goes on the id, with
// the count left neutral.
func TestFooterIDTakesWorstSeverity(t *testing.T) {
	fs := []results.Finding{
		{File: "a.go", Line: 1, Inspection: "Mixed", Name: "Mixed", Severity: "weak-warning", Description: "a"},
		{File: "a.go", Line: 2, Inspection: "Mixed", Name: "Mixed", Severity: "error", Description: "b"},
	}
	var b strings.Builder
	Render(&b, fs, 0, Options{Color: true}, true)
	if want := "  \x1b[1m2\x1b[0m  \x1b[31mMixed\x1b[0m  Mixed"; !strings.Contains(b.String(), want) {
		t.Errorf("footer row is not a neutral count and a red id:\n%q", b.String())
	}
}

// A severity the ladder does not know is one a project's own inspection profile
// defined, and results.Rank puts it level with error so the floor cannot drop
// it unseen. The report has to read the same ladder, or the finding it was made
// to keep arrives as the dimmest thing on the page: a second ladder here ranked
// an unknown at the bottom, which lost the footer row to the info finding
// beside it and left the summary of a run with nothing but custom severities in
// no color at all.
func TestUnknownSeverityIsRankedAndColoredAsAnError(t *testing.T) {
	// The info finding comes first, so the row's color is the ladder's answer
	// and not the order the map happened to be filled in.
	fs := []results.Finding{
		{File: "a.go", Line: 1, Inspection: "Custom", Name: "Profile rule", Severity: "info", Description: "a"},
		{File: "a.go", Line: 2, Inspection: "Custom", Name: "Profile rule", Severity: "server problem", Description: "b"},
	}
	var b strings.Builder
	Render(&b, fs, 0, Options{Color: true}, true)
	got := b.String()
	for _, want := range []string{
		"\x1b[31mserver problem\x1b[0m", // the row's own severity column
		"\x1b[31mCustom\x1b[0m",         // the footer id, taking the worst of the two
		"\x1b[1m\x1b[31m✖ 2 findings",   // and the verdict for the whole run
	} {
		if !strings.Contains(got, want) {
			t.Errorf("an unknown severity is not drawn as an error — no %q in:\n%q", want, got)
		}
	}
}

// Columns are measured in display cells, not runes: a wide rune eats two, so
// rune-counted padding would leave the trailing column ragged.
func TestRenderWideRunes(t *testing.T) {
	fs := []results.Finding{
		{File: "a.go", Line: 1, Inspection: "Spell", Severity: "typo", Spelling: true, Description: "Typo: 日本語"},
		{File: "a.go", Line: 2, Inspection: "Unused", Severity: "typo", Spelling: true, Description: "Typo: package"},
	}
	var b strings.Builder
	Render(&b, fs, 0, Options{}, true)
	rows := strings.Split(b.String(), "\n")[2:4]
	column := func(row, id string) int {
		return runewidth.StringWidth(row[:strings.Index(row, id)])
	}
	if at0, at1 := column(rows[0], "Spell"), column(rows[1], "Unused"); at0 != at1 {
		t.Errorf("id column starts at %d and %d:\n%s\n%s", at0, at1, rows[0], rows[1])
	}
}

// A terminal squeezes the description column so the inspection id still lands
// on the same line, however narrow it gets; a pipe (Width 0) keeps every
// message whole.
func TestRenderTruncates(t *testing.T) {
	long := strings.Repeat("x", 200)
	fs := []results.Finding{{File: "a.go", Line: 1, Inspection: "Long", Severity: "warning", Description: long}}

	for _, width := range []int{120, 80, 40, 30} {
		var b strings.Builder
		Render(&b, fs, 0, Options{Width: width}, true)
		row := strings.Split(b.String(), "\n")[2]
		if w := runewidth.StringWidth(row); w != width {
			t.Errorf("row is %d columns wide, want %d: %q", w, width, row)
		}
		if !strings.Contains(row, "…  Long") {
			t.Errorf("row does not end in an ellipsis and the id: %q", row)
		}
	}

	var b strings.Builder
	Render(&b, fs, 0, Options{}, true)
	if !strings.Contains(b.String(), long) {
		t.Error("a pipe truncated the description")
	}
}

// An id long enough to leave no message behind it is the column that goes: the
// footer still names it, and a row of cut-off prose names nothing.
func TestRenderDropsUnaffordableID(t *testing.T) {
	id := "PhpMultipleClassDeclarationsInspection"
	fs := []results.Finding{{File: "a.go", Line: 1, Inspection: id, Severity: "weak-warning", Description: strings.Repeat("x", 200)}}

	var b strings.Builder
	Render(&b, fs, 0, Options{Width: 70}, true)
	row := strings.Split(b.String(), "\n")[2]
	if w := runewidth.StringWidth(row); w != 70 {
		t.Errorf("row is %d columns wide, want 70: %q", w, row)
	}
	if strings.Contains(row, id) {
		t.Errorf("a 70-column terminal kept a 37-column id over the message: %q", row)
	}
	if n := strings.Count(row, "x"); n < minMsg {
		t.Errorf("the message got %d columns, want at least %d: %q", n, minMsg, row)
	}

	// Wide enough for both: the id comes back.
	b.Reset()
	Render(&b, fs, 0, Options{Width: 100}, true)
	if row := strings.Split(b.String(), "\n")[2]; !strings.HasSuffix(row, id) {
		t.Errorf("a 100-column terminal dropped the id: %q", row)
	}
}

// The message is the column the report exists for, so no width drops it: a
// terminal too narrow to hold minStub columns of it gets a row that spills,
// which the reader can see, rather than a line number and a severity beside a
// blank, which reads as a finding with nothing wrong.
func TestRenderNeverCutsTheMessageAway(t *testing.T) {
	fs := []results.Finding{{
		File: "a.go", Line: 123, Inspection: "PhpMultipleClassDeclarationsInspection",
		Severity: "weak-warning", Description: strings.Repeat("x", 200),
	}}
	// 21 is where the fixed columns and their separators eat a three-digit
	// line and a weak-warning whole; the CJK pass is where a one-column
	// budget used to be handed a two-column ellipsis.
	for name, cjk := range map[string]bool{"default": false, "East Asian": true} {
		t.Run(name, func(t *testing.T) {
			ambiguousWidth(t, cjk)
			for _, width := range []int{40, 30, 24, 22, 21, 12, 1} {
				var b strings.Builder
				Render(&b, fs, 0, Options{Width: width}, true)
				row := strings.Split(b.String(), "\n")[2]
				if !strings.Contains(row, "x…") {
					t.Errorf("at width %d the row lost its message: %q", width, row)
				}
				// What a row spills is the floor and nothing beyond it: the
				// fixed columns "  123  weak-warning  " are 21, and the
				// message they leave no room for is minStub.
				if w := runewidth.StringWidth(row); w > max(width, 21+minStub) {
					t.Errorf("at width %d the row is %d columns wide: %q", width, w, row)
				}
			}
		})
	}
}

// Nothing the report draws may spill past the terminal's margin, at any width
// it is worth aligning for. The file header is the exception the loop skips: a
// path is one field, and cutting it costs the reader the file.
func TestNothingSpillsPastTheMargin(t *testing.T) {
	fs := append(fixtures(), results.Finding{
		File: "src/a.php", Line: 7, Inspection: "PhpMultipleClassDeclarationsInspection",
		Name: "Multiple class declarations", Severity: "weak-warning",
		Description: "Multiple definitions exist for class 'JsonSerializable'",
		Element:     `\Drupal\acme_api\VO\Age JsonSerializable`, Qualified: true,
	})
	// Once the way this machine measures and once the way a CJK locale does,
	// where every East-Asian Ambiguous rune the report draws — the rule, the
	// ellipsis a cut column ends in — costs two columns rather than one.
	for name, cjk := range map[string]bool{"default": false, "East Asian": true} {
		t.Run(name, func(t *testing.T) {
			ambiguousWidth(t, cjk)
			for _, width := range []int{200, 120, 103, 90, 80, 70, 60} {
				var b strings.Builder
				Render(&b, fs, 3, Options{Width: width}, true)
				for _, row := range strings.Split(b.String(), "\n") {
					if strings.HasPrefix(row, "src/") {
						continue
					}
					if w := runewidth.StringWidth(row); w > width {
						t.Errorf("at width %d a row is %d columns wide: %q", width, w, row)
					}
				}
			}
		})
	}
}

// ambiguousWidth fixes, for the length of one test, whether the package
// measures an East-Asian Ambiguous rune as one column or two. Any test that
// asserts an exact width has to say which, or it is really asserting something
// about the contributor's locale and goes red on a CJK machine. go-runewidth
// reads its RUNEWIDTH_* variable once, from init, so t.Setenv comes far too
// late; the condition that reading built is what has to be set, and put back,
// by hand.
func ambiguousWidth(t *testing.T, on bool) {
	t.Helper()
	was := runewidth.DefaultCondition.EastAsianWidth
	runewidth.DefaultCondition.EastAsianWidth = on
	t.Cleanup(func() { runewidth.DefaultCondition.EastAsianWidth = was })
}

// The footer is the other way up: there the id is the subject and the name is
// the gloss, so a narrow terminal cuts the name.
func TestFooterCutsTheNameNotTheID(t *testing.T) {
	id := "PhpConditionAlreadyCheckedInspection"
	fs := []results.Finding{{
		File: "a.go", Line: 1, Inspection: id, Severity: "warning",
		Name: "Condition always evaluates to 'true/false'", Description: "x",
	}}
	var b strings.Builder
	Render(&b, fs, 0, Options{Width: 60}, true)
	row := ""
	for _, r := range strings.Split(b.String(), "\n") {
		if strings.HasPrefix(r, "  1  "+id) {
			row = r
		}
	}
	if row == "" {
		t.Fatalf("the footer cut the id:\n%s", b.String())
	}
	if w := runewidth.StringWidth(row); w != 60 || !strings.HasSuffix(row, "…") {
		t.Errorf("footer row is %d columns and does not end in a cut name: %q", w, row)
	}
}

// The name goes first, but a terminal too narrow to hold the id beside a
// dropped name cuts the id too: an uncut id wrapped, which is the wall of text
// the whole of the fitting exists to prevent.
func TestFooterCutsAnIDThatOutgrowsTheTerminal(t *testing.T) {
	id := "PhpMultipleClassDeclarationsInspection"
	fs := []results.Finding{{
		File: "a.go", Line: 1, Inspection: id, Severity: "warning",
		Name: "Multiple class declarations", Description: "x",
	}}
	for name, cjk := range map[string]bool{"default": false, "East Asian": true} {
		t.Run(name, func(t *testing.T) {
			ambiguousWidth(t, cjk)
			for _, width := range []int{40, 30, 20} {
				var b strings.Builder
				Render(&b, fs, 0, Options{Width: width}, true)
				row := ""
				for _, r := range strings.Split(b.String(), "\n") {
					if strings.HasPrefix(r, "  1  Php") {
						row = r
					}
				}
				if row == "" {
					t.Fatalf("at width %d the footer lost its id:\n%s", width, b.String())
				}
				if w := runewidth.StringWidth(row); w > width {
					t.Errorf("at width %d the footer row is %d columns wide: %q", width, w, row)
				}
				if !strings.HasSuffix(row, "…") {
					t.Errorf("at width %d the footer row is not a cut id: %q", width, row)
				}
			}
		})
	}
}

// A qualified name is cut from the left, so the squeezed column still holds
// the part that tells one finding from the next.
func TestRenderClipsQualifiedElementFromTheLeft(t *testing.T) {
	fs := []results.Finding{{
		File: "a.go", Line: 1, Inspection: "PhpUnused", Severity: "weak-warning",
		Description: "Method is never used.",
		Element:     `\Drupal\gds_main\VO\Beneficiary::getName`, Qualified: true,
	}}
	var b strings.Builder
	Render(&b, fs, 0, Options{Width: 72}, true)
	row := strings.Split(b.String(), "\n")[2]
	if !strings.Contains(row, "…") || !strings.Contains(row, "::getName") || strings.Contains(row, `\Drupal`) {
		t.Errorf("the element was cut from the wrong end: %q", row)
	}
}

// The element column is a hint beside the message, so it lives on what the
// message leaves behind: it is squeezed to the spare room, dropped when the
// spare will not hold a name, and never paid for out of the description.
func TestRenderElementLivesOnSpareRoom(t *testing.T) {
	long := results.Finding{
		File: "a.go", Line: 1, Inspection: "Long", Severity: "warning",
		Description: strings.Repeat("d", 200),
		Element:     strings.Repeat("e", 60),
	}
	short := long
	short.Description = "Method is never used."

	var b strings.Builder
	Render(&b, []results.Finding{short}, 0, Options{Width: 80}, true)
	row := strings.Split(b.String(), "\n")[2]
	if w := runewidth.StringWidth(row); w != 80 {
		t.Errorf("row is %d columns wide, want 80: %q", w, row)
	}
	if e := strings.Count(row, "e"); !strings.Contains(row, "e…") || e < minElem {
		t.Errorf("the element column got %d columns, want the room the message left: %q", e, row)
	}
	if !strings.Contains(row, short.Description) {
		t.Errorf("the message was cut to make room for the element: %q", row)
	}

	// A message that wants the whole row gets it; there is no spare to name
	// anything in, and half a name is worth less than the words it would cost.
	b.Reset()
	Render(&b, []results.Finding{long}, 0, Options{Width: 80}, true)
	row = strings.Split(b.String(), "\n")[2]
	if w := runewidth.StringWidth(row); w != 80 {
		t.Errorf("row is %d columns wide, want 80: %q", w, row)
	}
	if strings.Contains(row, "e") {
		t.Errorf("the element column survived a message that wanted the room: %q", row)
	}

	// A pipe wants the data: nothing is cut, and the element still follows the
	// description.
	b.Reset()
	Render(&b, []results.Finding{long}, 0, Options{}, true)
	if !strings.Contains(b.String(), strings.Repeat("d", 200)+"  "+strings.Repeat("e", 60)) {
		t.Errorf("a pipe cut a row: %q", b.String())
	}
}
