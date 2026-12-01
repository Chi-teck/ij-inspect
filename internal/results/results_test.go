package results

import (
	"os"
	"path/filepath"
	"testing"
)

func parse(t *testing.T) Set {
	t.Helper()
	s, err := Parse("testdata", "/home/user/project")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestParseCounts(t *testing.T) {
	s := parse(t)
	if s.Files != 8 { // .descriptions.json is skipped despite matching *.json
		t.Errorf("files = %d, want 8", s.Files)
	}
	// BareList 2 + DuplicatedCode 2 + aggregate 0 (nested location lists) +
	// Grazie 1 + GrazieStyle 1 + PhpCS 0 (all tool failures) + PhpUnused 2 +
	// Spelling 2.
	if len(s.Findings) != 10 {
		t.Fatalf("findings = %d, want 10", len(s.Findings))
	}
	for _, f := range s.Findings {
		if f.File == "" || f.Inspection == "" {
			t.Errorf("incomplete finding: %+v", f)
		}
	}
	// Nothing in the fixtures is malformed — the aggregate file's nested
	// location lists are a shape this expects, not an entry it lost.
	if len(s.SkippedFiles) != 0 || s.SkippedEntries != 0 {
		t.Errorf("healthy fixtures counted as skipped: %v, %d entries", s.SkippedFiles, s.SkippedEntries)
	}
}

// A result file whose problems key is null or absent is how the IDE says it
// found nothing in that scope. It is a clean file, not a broken one, and the
// findings of every file beside it depend on it being read that way.
func TestParseCleanFile(t *testing.T) {
	for _, body := range []string{`{"problems": null}`, `{}`, `{"problems": []}`} {
		t.Run(body, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "Empty.json", body)
			copyFixture(t, dir, "PhpUnused.json")

			s, err := Parse(dir, "/home/user/project")
			if err != nil {
				t.Fatal(err)
			}
			if s.Files != 2 {
				t.Errorf("files = %d, want 2", s.Files)
			}
			if len(s.Findings) != 2 { // PhpUnused's two, and none lost with them
				t.Errorf("findings = %d, want 2", len(s.Findings))
			}
			if len(s.SkippedFiles) != 0 {
				t.Errorf("a clean file was called unreadable: %v", s.SkippedFiles)
			}
		})
	}
}

// An IDE killed mid-write leaves a half-finished file behind. Failing the whole
// run on it would throw away the results that did survive — and under --cache
// there is no rerun coming to replace them — so it is skipped and named.
func TestParseSkipsUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "Truncated.json", `{"problems": [{"file": "file://$PROJECT_DIR$/a.php", "line":`)
	write(t, dir, "NotJSON.json", "\x00\x01 not json at all")
	copyFixture(t, dir, "PhpUnused.json")

	s, err := Parse(dir, "/home/user/project")
	if err != nil {
		t.Fatalf("one broken file failed the whole parse: %v", err)
	}
	if s.Files != 1 {
		t.Errorf("files = %d, want 1", s.Files)
	}
	if len(s.Findings) != 2 {
		t.Errorf("findings = %d, want 2 — the healthy file went down with the broken one", len(s.Findings))
	}
	if len(s.SkippedFiles) != 2 {
		t.Fatalf("skipped files = %v, want both", s.SkippedFiles)
	}
	for _, p := range s.SkippedFiles {
		if filepath.Dir(p) != dir { // the caller prints these, so they must be findable
			t.Errorf("skipped file %q is not a path in %q", p, dir)
		}
	}
}

// A result file that holds nothing but `null` is the one broken shape that does
// not look broken: unmarshalling a JSON null succeeds into both of the shapes
// Parse tries and leaves each of them empty. Read as clean it would be counted
// among the files parsed, and everything its inspection found would go missing
// with no line on stderr to say so.
func TestParseSkipsNullFile(t *testing.T) {
	for _, body := range []string{"null", " null\n"} {
		t.Run(body, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "Null.json", body)
			copyFixture(t, dir, "PhpUnused.json")

			s, err := Parse(dir, "/home/user/project")
			if err != nil {
				t.Fatal(err)
			}
			if s.Files != 1 {
				t.Errorf("files = %d, want 1 — a null file passed for one the IDE had nothing to say about", s.Files)
			}
			if len(s.SkippedFiles) != 1 || filepath.Base(s.SkippedFiles[0]) != "Null.json" {
				t.Fatalf("skipped files = %v, want the null one", s.SkippedFiles)
			}
			if len(s.Findings) != 2 {
				t.Errorf("findings = %d, want 2 — the healthy file went down with the null one", len(s.Findings))
			}
		})
	}
}

// A drifted field type loses the whole record — encoding/json decodes the
// siblings and returns the error anyway. That record is a real finding, so
// skipping it is only tolerable while the count says it happened.
func TestParseCountsUnreadableEntries(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "Drift.json", `{"problems": [
	 {"file": "file://$PROJECT_DIR$/a.php", "line": 3, "problem_class": {"id": "Ok", "severity": "WARNING"}, "description": "first"},
	 {"file": "file://$PROJECT_DIR$/b.php", "line": "12", "problem_class": {"id": "Drifted", "severity": "WARNING"}, "description": "line came as a string"},
	 {"file": "file://$PROJECT_DIR$/c.php", "line": 9, "problem_class": {"id": "Ok", "severity": "WARNING"}, "description": "last"}
	]}`)
	// The aggregate's nested lists go through the same branch and must stay
	// silent: they are the export's shape, not a finding gone missing.
	copyFixture(t, dir, "DuplicatedCode_aggregate.json")

	s, err := Parse(dir, "/home/user/project")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Findings) != 2 {
		t.Errorf("findings = %d, want 2 — the entries beside the broken one are fine", len(s.Findings))
	}
	if s.SkippedEntries != 1 {
		t.Errorf("skipped entries = %d, want 1", s.SkippedEntries)
	}
}

// A scoped run sometimes writes the same finding two or three times over —
// byte-identical entries appended by the IDE, one finding per analysis pass,
// not one finding per copy. The copies collapse; an entry that differs in any
// field is a finding in its own right and stays.
func TestParseCollapsesDuplicates(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "Tripled.json", `{"problems": [
	 {"file": "file://$PROJECT_DIR$/a.go", "line": 7, "highlighted_element": "Fprintf", "problem_class": {"id": "Go", "severity": "WARNING"}, "description": "one"},
	 {"file": "file://$PROJECT_DIR$/a.go", "line": 7, "highlighted_element": "Fprintf", "problem_class": {"id": "Go", "severity": "WARNING"}, "description": "one"},
	 {"file": "file://$PROJECT_DIR$/a.go", "line": 7, "highlighted_element": "Fprintf", "problem_class": {"id": "Go", "severity": "WARNING"}, "description": "one"},
	 {"file": "file://$PROJECT_DIR$/a.go", "line": 7, "highlighted_element": "Fprintf", "problem_class": {"id": "Go", "severity": "WARNING"}, "description": "two, same place"},
	 {"file": "file://$PROJECT_DIR$/a.go", "line": 9, "highlighted_element": "Fprintln", "problem_class": {"id": "Go", "severity": "WARNING"}, "description": "one"}
	]}`)

	s, err := Parse(dir, "/home/user/project")
	if err != nil {
		t.Fatal(err)
	}
	// The tripled entry is one finding; the different description at the same
	// place and the same description elsewhere are two more.
	if len(s.Findings) != 3 {
		t.Fatalf("findings = %d, want 3", len(s.Findings))
	}
}

// Two typos in `$teh = $teh + 1;` are two typos: the word, the line, the file
// and the description are the same for both, and only the offset of the
// highlight says there were two of them. Any per-token sniff can fire twice on
// one line the same way, so a key blind to the offset would drop the second
// occurrence: from the rows, from the per-inspection count, and from the
// verdict. Nothing on stderr would say it happened.
func TestParseKeepsRepeatsOnOneLine(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "SpellCheckingInspection.json", `{"problems": [
	 {"file": "file://$PROJECT_DIR$/a.php", "line": 12, "offset": 5, "length": 3, "highlighted_element": "teh", "problem_class": {"id": "SpellCheckingInspection", "severity": "TYPO"}, "description": "Typo: In word 'teh'"},
	 {"file": "file://$PROJECT_DIR$/a.php", "line": 12, "offset": 13, "length": 3, "highlighted_element": "teh", "problem_class": {"id": "SpellCheckingInspection", "severity": "TYPO"}, "description": "Typo: In word 'teh'"},
	 {"file": "file://$PROJECT_DIR$/a.php", "line": 12, "offset": 21, "length": 3, "highlighted_element": "teh", "problem_class": {"id": "SpellCheckingInspection", "severity": "TYPO"}, "description": "Typo: In word 'teh'"},
	 {"file": "file://$PROJECT_DIR$/a.php", "line": 12, "offset": 21, "length": 3, "highlighted_element": "teh", "problem_class": {"id": "SpellCheckingInspection", "severity": "TYPO"}, "description": "Typo: In word 'teh'"}
	]}`)

	s, err := Parse(dir, "/home/user/project")
	if err != nil {
		t.Fatal(err)
	}
	// Three occurrences on the line, and the fourth entry is a copy of the
	// third down to its coordinates — the duplication this collapses.
	if len(s.Findings) != 3 {
		t.Fatalf("findings = %d, want 3", len(s.Findings))
	}
}

// The key is the finding as the report will show it, and nothing besides. The
// export also names the module and the language an entry was found in, which
// nothing reads and no row prints. Two entries differing only there are one row
// printed twice, kept apart — while Finding carried those fields — by a
// difference the reader is never shown.
func TestParseCollapsesEntriesDifferingOnlyInModule(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "PhpUnused.json", `{"problems": [
	 {"file": "file://$PROJECT_DIR$/a.php", "line": 7, "module": "acme", "language": "PHP", "highlighted_element": "$builder", "problem_class": {"id": "PhpUnused", "severity": "WARNING"}, "description": "Variable is never used"},
	 {"file": "file://$PROJECT_DIR$/a.php", "line": 7, "module": "acme_tests", "language": "PHP", "highlighted_element": "$builder", "problem_class": {"id": "PhpUnused", "severity": "WARNING"}, "description": "Variable is never used"}
	]}`)

	s, err := Parse(dir, "/home/user/project")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Findings) != 1 {
		t.Fatalf("findings = %d, want 1 — the second is the first row over again", len(s.Findings))
	}
}

// An inspection that lists its findings one per line, and writes no markup
// while it does it, used to reach the report with those line breaks intact. A
// row of columns padded to a measured width then became two rows, the second of
// them starting in column one and the columns of every row under it out of
// true. The description is not the only text on that row, so the element beside
// it is flattened here too.
func TestParseFlattensRows(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "PhpUnused.json", `{"problems": [
	 {"file": "file://$PROJECT_DIR$/a.php", "line": 7, "highlighted_element": "function  compute()\n{", "problem_class": {"id": "PhpUnused", "severity": "WARNING"}, "description": "Never used:\n\t- one\r\n\t- two"}
	]}`)

	s, err := Parse(dir, "/home/user/project")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(s.Findings))
	}
	if got := s.Findings[0].Description; got != "Never used: - one - two" {
		t.Errorf("description = %q, want it on one line", got)
	}
	if got := s.Findings[0].Element; got != "function compute() {" {
		t.Errorf("element = %q, want it on one line", got)
	}
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func copyFixture(t *testing.T, dir, name string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A scope like app/[slug] names a results directory that reads as a character
// class to a glob, which then matches nothing at all — the findings the IDE
// wrote would go unreported and the run would pass.
func TestParseBracketedDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj+app+[slug]")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"PhpUnused.json", ".descriptions.json"} {
		copyFixture(t, dir, name)
	}
	s, err := Parse(dir, "/home/user/project")
	if err != nil {
		t.Fatal(err)
	}
	if s.Files != 1 { // .descriptions.json is still skipped
		t.Errorf("files = %d, want 1", s.Files)
	}
	if len(s.Findings) != 2 {
		t.Errorf("findings = %d, want 2", len(s.Findings))
	}
}

func TestSeverities(t *testing.T) {
	bySeverity := map[string]int{}
	spelling := 0
	for _, f := range parse(t).Findings {
		bySeverity[f.Severity]++
		if f.Spelling {
			spelling++
		}
	}
	want := map[string]int{
		"error": 1, "weak-warning": 4, "made_up": 1,
		"typo": 2, "grammar_error": 1, "style_suggestion": 1,
	}
	for sev, n := range want {
		if bySeverity[sev] != n {
			t.Errorf("severity %q = %d, want %d", sev, bySeverity[sev], n)
		}
	}
	if spelling != 4 {
		t.Errorf("spelling findings = %d, want 4", spelling)
	}
}

// Grazie's STYLE_WARNING and STYLE_ERROR are kinds like TYPO, not severities a
// profile defined. Unrecognized, they ranked as errors: past every floor and
// painted red, for a note on sentence length.
func TestParseGrazieStyleKinds(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "GrazieStyle.json", `{"problems": [
	 {"file": "file://$PROJECT_DIR$/a.php", "line": 3, "problem_class": {"id": "GrazieStyle", "severity": "STYLE_WARNING"}, "description": "one"},
	 {"file": "file://$PROJECT_DIR$/a.php", "line": 4, "problem_class": {"id": "GrazieStyle", "severity": "STYLE_ERROR"}, "description": "two"}
	]}`)
	s, err := Parse(dir, "/home/user/project")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Findings) != 2 {
		t.Fatalf("findings = %d, want 2", len(s.Findings))
	}
	for _, f := range s.Findings {
		if !f.Spelling || Rank(f.Severity) != Rank("info") {
			t.Errorf("%s: Spelling = %v, Rank = %d, want a spelling kind ranked with info", f.Severity, f.Spelling, Rank(f.Severity))
		}
	}
}

func TestPathsAndFallbacks(t *testing.T) {
	byInspection := map[string]Finding{}
	for _, f := range parse(t).Findings {
		if _, seen := byInspection[f.Inspection]; !seen {
			byInspection[f.Inspection] = f
		}
	}
	if got := byInspection["DuplicatedCode"].File; got != "app/modules/acme_api/src/RequestBuilder.php" {
		t.Errorf("$PROJECT_DIR$ not stripped: %q", got)
	}
	// Unknown macro prefixes survive untouched (minus file://) — and are marked
	// as such, since no ignore rule anchored at the root can match them.
	if got := byInspection["BareList"].File; got != "$USER_HOME$/elsewhere/Odd.php" {
		t.Errorf("unknown prefix mangled: %q", got)
	}
	if !byInspection["BareList"].Outside {
		t.Error("a path outside the project root is not marked Outside")
	}
	if byInspection["DuplicatedCode"].Outside {
		t.Error("a $PROJECT_DIR$ path is marked Outside")
	}
	// No problem_class.id → the result file's stem.
	if byInspection["BareList"].Severity != "made_up" {
		t.Errorf("stem-fallback finding lost its severity: %+v", byInspection["BareList"])
	}
}

// Only a path that really is below the project root may be reported as
// relative: a path rule like vendor/ is anchored there, so anything else has to
// say it could not be placed rather than pass an absolute path off as relative.
func TestRelativize(t *testing.T) {
	const root = "/home/user/project"
	cases := []struct {
		name, in, want string
		rooted         bool
	}{
		{"the project macro", "file://$PROJECT_DIR$/src/x.php", "src/x.php", true},
		{"the project macro climbing out", "file://$PROJECT_DIR$/../lib/x.php", "/home/user/lib/x.php", false},
		{"the project macro climbing out and back in", "file://$PROJECT_DIR$/../project/src/x.php", "src/x.php", true},
		{"an absolute path below the root", "file://" + root + "/src/x.php", "src/x.php", true},
		{"the root itself", "file://" + root, ".", true},
		{"a directory whose name begins with two dots", "file://" + root + "/..bak/src/x.php", "..bak/src/x.php", true},
		{"another macro", "file://$USER_HOME$/elsewhere/Odd.php", "$USER_HOME$/elsewhere/Odd.php", false},
		{"a sibling of the root", "file:///home/user/other/vendor/x.php", "/home/user/other/vendor/x.php", false},
		{"a symlinked directory resolved out of the tree", "file:///opt/shared/vendor/x.php", "/opt/shared/vendor/x.php", false},
		{"a relative path, which Rel cannot place", "src/x.php", "src/x.php", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, rooted := relativize(c.in, root)
			if got != c.want || rooted != c.rooted {
				t.Errorf("relativize(%q) = %q, %v, want %q, %v", c.in, got, rooted, c.want, c.rooted)
			}
		})
	}
}

// Elements survive parsing where the export names something, and stay empty
// where naming it would only repeat the description or the file's first line.
func TestParseElements(t *testing.T) {
	byDescription := map[string]string{}
	for _, f := range parse(t).Findings {
		byDescription[f.Description] = f.Element
	}
	want := map[string]string{
		"Function is never used.":     `\acme_api_install`,
		"Constant is never used.":     `\Drupal\acme_api\VO\Beneficiary MAX_LENGTH`,
		"Duplicate code: lines 1-144": "", // <?php at line 1
		"Duplicate code: lines 1-61":  "", // and the same finding, exported as HTML
		"Typo: In word 'Iterator'":    "", // already in the description
		"Long sentences (40 words here) are harder to read, according to the research; consider splitting": "empty.",
	}
	for desc, elem := range want {
		if got, ok := byDescription[desc]; !ok {
			t.Errorf("no finding with description %q", desc)
		} else if got != elem {
			t.Errorf("element of %q = %q, want %q", desc, got, elem)
		}
	}
}

// Some inspections write their description as the tooltip they were meant to
// be. What reaches the report is one line of text either way; what only a
// description with markup gets is its tags read and thrown away, since a
// description is allowed to contain a pointy bracket of its own.
func TestDescribe(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"a list of alternatives becomes a sentence",
			"<ul><li>Method owner class is never instantiated OR</li><li>All instantiations are unreachable.</li></ul>",
			"Method owner class is never instantiated OR; All instantiations are unreachable."},
		{"a list written across lines is punctuated once",
			"<html>\n <ul>\n  <li>one</li>\n  <li>two</li>\n </ul>\n</html>",
			"one; two"},
		{"the sentence introducing a list keeps its distance from it",
			"<p>Alternatives:</p><ul><li>one</li><li>two</li></ul>",
			"Alternatives: one; two"},
		{"paragraphs are two sentences, not one word",
			"<html><p>Field 'x' is never used.</p><p>Consider removing it.</p></html>",
			"Field 'x' is never used. Consider removing it."},
		{"divs are a sentence too",
			"<div>Assigned expression type</div><div>is not assignable</div>",
			"Assigned expression type is not assignable"},
		{"a table's cells stay separate words",
			"<table><tr><td>left</td><td>right</td></tr></table>",
			"left right"},
		// The trailing separator a list grows is the function's own; a semicolon
		// the IDE wrote is the finding itself, and trimming by cutset took both.
		{"a semicolon the description is about survives",
			"<html>Statement should end with <code>;</code></html>",
			"Statement should end with ;"},
		{"a list item may end in a semicolon of its own",
			"<html><ul><li>use <code>foo;</code></li></ul></html>",
			"use foo;"},
		{"code spans go, their contents stay",
			"<code>n=r.nextNode()</code> used as condition",
			"n=r.nextNode() used as condition"},
		{"a styled tooltip is unwrapped and unescaped",
			`<html>Assigned expression type <code><span style="">&lt;T&#32;extends&nbsp;{}&gt;</span></code> is not assignable</html>`,
			"Assigned expression type <T extends {}> is not assignable"},
		{"a line break in a code sample is at least a space",
			"<html><pre><code>{<br>&#32;&#32;foo</code></pre> is not assignable</html>",
			"{ foo is not assignable"},
		{"text is not markup for being pointy",
			"Unnecessary non-capturing group <value>",
			"Unnecessary non-capturing group <value>"},
		{"an unclosed tag in a code sample is source text, not markup",
			"Expression a<b>c is always true",
			"Expression a<b>c is always true"},
		{"a description without markup keeps its wording",
			"Expression $a < $b is always true",
			"Expression $a < $b is always true"},
		// One line of the report is one row of a table whose columns were
		// padded to a measured width. A newline in a description makes two
		// rows of one, the second of them starting in column one; a tab and a
		// carriage return are measured as nothing and print as movement, which
		// is the same damage without the visible break.
		{"a description without markup is flattened all the same",
			"Method is never used:\n  \t- one\r\n  - two",
			"Method is never used: - one - two"},
		// Reachable through the markup path only: the export writes the escape
		// as an entity, and nothing is an escape character again until
		// html.UnescapeString has run. Left in, it takes the bytes after it for
		// a control sequence and the report's own colors with them.
		{"an escape smuggled in as an entity never reaches the terminal",
			"<html>Field <code>x</code>&#27;[31m is never used</html>",
			"Field x [31m is never used"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := describe(c.in); got != c.want {
				t.Errorf("describe = %q, want %q", got, c.want)
			}
		})
	}
}

func TestElement(t *testing.T) {
	// A qualified name long enough to be cut, and the source line it came from.
	long := `\Drupal\acme_api\EventSubscriber\HttpSubscriber onKernelResponse`
	minified := `{3675:function(e,t,n){"use strict";var r=this&&this.__awaiter||function(e,t){}}`

	cases := []struct {
		name      string
		p         problem
		want      string
		qualified bool
	}{
		{"symbol fqname wins over the highlighted line",
			problem{Line: 13, Description: "Function is never used.", HighlightedElement: "function acme_api_install(): void {",
				EntryPoint: entryPoint{"phpFunction", `\acme_api_install`}}, `\acme_api_install`, true},
		{"a file entry point falls back to the highlighted element",
			problem{Line: 46, Description: "Variable is never used", HighlightedElement: "$builder",
				EntryPoint: entryPoint{"file", "file://$PROJECT_DIR$/src/RequestBuilder.php"}}, "$builder", false},
		{"a fqname that is really a file url falls back too",
			problem{Line: 46, Description: "Variable is never used", HighlightedElement: "$builder",
				EntryPoint: entryPoint{"phpFile", "file://$PROJECT_DIR$/src/RequestBuilder.php"}}, "$builder", false},
		{"the opening tag names the file, not the finding",
			problem{Line: 1, Description: "Duplicate code: lines 1-68", HighlightedElement: "<?php"}, "", false},
		{"the same tag below the preamble is still not a name",
			problem{Line: 21, Description: "Short opening tag", HighlightedElement: "<?"}, "", false},
		{"a preamble token below line 1 is kept",
			problem{Line: 21, Description: "Duplicate code: lines 21-40", HighlightedElement: "<?php"}, "<?php", false},
		{"an element the description already quotes",
			problem{Line: 46, Description: "Typo: In word 'Iterator'", HighlightedElement: "Iterator"}, "", false},
		{"punctuation names nothing",
			problem{Line: 3, Description: "Comma expression", HighlightedElement: ","}, "", false},
		{"nothing highlighted",
			problem{Line: 3, Description: "Something"}, "", false},
		{"a long qualified name keeps its tail",
			problem{Line: 20, Description: "Method is never used.", EntryPoint: entryPoint{"phpMethod", long}},
			`…al\acme_api\EventSubscriber\HttpSubscriber onKernelResponse`, true},
		{"long source text keeps its head",
			problem{Line: 1, Description: "Method expression is not of Function type", HighlightedElement: minified},
			`{3675:function(e,t,n){"use strict";var r=this&&this.__await…`, false},
		{"whitespace is collapsed",
			problem{Line: 7, Description: "Function is never used.", HighlightedElement: "function  foo()\n{"}, "function foo() {", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, qualified := element(c.p)
			if got != c.want {
				t.Errorf("element = %q, want %q", got, c.want)
			}
			// Which end of the name discriminates decides which end a narrow
			// report may cut, so it is part of the answer.
			if qualified != c.qualified {
				t.Errorf("element %q qualified = %v, want %v", got, qualified, c.qualified)
			}
			if n := len([]rune(got)); n > maxElement {
				t.Errorf("element is %d runes wide, want at most %d", n, maxElement)
			}
		})
	}
}

func TestToolFailures(t *testing.T) {
	s := parse(t)
	if len(s.ToolFailures) != 2 {
		t.Fatalf("tool failures = %+v, want 2 distinct", s.ToolFailures)
	}
	if s.ToolFailures[0].Count != 2 || s.ToolFailures[1].Count != 1 {
		t.Errorf("counts = %d, %d, want 2, 1", s.ToolFailures[0].Count, s.ToolFailures[1].Count)
	}
}

// A failure heads its description; a finding that quotes the same words buries
// them in a sentence. Telling them apart is what keeps a real finding out of
// the failure list, where it would vanish from the report and close the run on
// a tool that started perfectly well.
func TestToolFailurePattern(t *testing.T) {
	cases := []struct {
		description string
		failure     bool
	}{
		{`phpcs: env: ‘php’: No such file or directory`, true},
		{`phpcs: com.intellij.execution.process.ProcessNotCreatedException: Cannot run program "/vendor/bin/phpcs"`, true},
		{`phpcs: com.intellij.execution.process.ProcessNotCreatedException`, true},
		{`Cannot run program "eslint": error=2, No such file or directory`, true},
		{`Cannot run program "php" (in directory "/srv/app"): error=2, No such file or directory`, true},
		{`phpcs: String "Cannot run program %s" does not require double quotes; use single quotes instead`, false},
		{`Hardcoded string literal: "Cannot run program"`, false},
		{`Typo: In word 'ProcessNotCreatedException'`, false},
		{`The catch of ProcessNotCreatedException is never reached`, false},
		// The phrase the failure heads with is a prefix of longer words, and
		// the exception is a suffix of longer names: without a boundary on the
		// right, both of these sentences are read as a tool that never ran.
		{`Cannot run programming constructs in this context`, false},
		{`MyProcessNotCreatedExceptionHandler is unused`, false},
		// What a multi-line finding looks like by the time it gets here, now
		// that describe flattens every description: one line whose second
		// sentence quotes the phrase. The anchor has to stay at the start of
		// the description for it, and at the start of the description it is
		// still an anchor for the unflattened form a later caller might hand
		// over.
		{`A real finding. Cannot run program "x" is quoted in its second sentence.`, false},
		{"A real finding.\nCannot run program \"x\" is quoted on line two.", false},
	}
	for _, c := range cases {
		if got := toolFailure.MatchString(c.description); got != c.failure {
			t.Errorf("toolFailure(%q) = %v, want %v", c.description, got, c.failure)
		}
	}
}

func TestRank(t *testing.T) {
	order := []string{"info", "weak-warning", "warning", "error"}
	for i, sev := range order[1:] {
		if Rank(sev) <= Rank(order[i]) {
			t.Errorf("Rank(%s) <= Rank(%s)", sev, order[i])
		}
	}
	for _, kind := range []string{"typo", "grammar_error", "style_suggestion", "style_warning", "style_error"} {
		if Rank(kind) != Rank("info") {
			t.Errorf("Rank(%q) = %d, want info's %d", kind, Rank(kind), Rank("info"))
		}
	}
	// A severity off the ladder is not a weak finding, it is an unmeasured one:
	// custom severities are a per-profile IDE feature and the platform ships
	// names of its own beyond the five, so this is where a team's own
	// ERROR-equivalent severity lands. Ranked with info it fell under the
	// default weak-warning floor and left no trace in the report at all.
	for _, sev := range []string{"made_up", "server problem", "text attributes", "blocker"} {
		if Rank(sev) != Rank("error") {
			t.Errorf("Rank(%q) = %d, want the top of the ladder, %d", sev, Rank(sev), Rank("error"))
		}
	}
}
