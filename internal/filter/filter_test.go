package filter

import (
	"testing"

	"github.com/Chi-teck/ij-inspect/internal/config"
	"github.com/Chi-teck/ij-inspect/internal/results"
)

func find(file, severity, inspection string) results.Finding {
	return results.Finding{
		File: file, Severity: severity, Inspection: inspection,
		Spelling: severity == "typo" || severity == "grammar_error" || severity == "style_suggestion",
	}
}

func apply(t *testing.T, cfg config.Config, fs ...results.Finding) (kept []results.Finding, dropped int) {
	t.Helper()
	return Apply(results.Set{Findings: fs}, cfg)
}

// base is the built-in default config: a severity floor and nothing else.
var base = config.Config{Severity: "weak-warning"}

func TestGlobalFloor(t *testing.T) {
	cfg := base
	cfg.Severity = "warning"
	kept, dropped := apply(t, cfg,
		find("a.go", "error", "X"),
		find("a.go", "warning", "X"),
		find("a.go", "weak-warning", "X"),
		find("a.go", "info", "X"),
	)
	if len(kept) != 2 || dropped != 2 {
		t.Fatalf("kept %d dropped %d, want 2/2", len(kept), dropped)
	}
}

// Spelling kinds rank level with info, so the severity floor decides them
// like any other finding.
func TestSpellingKindsFollowTheFloor(t *testing.T) {
	typo := find("a.go", "typo", "SpellCheckingInspection")
	if kept, _ := apply(t, base, typo); len(kept) != 0 {
		t.Fatal("typo kept above the floor")
	}
	cfg := base
	cfg.Severity = "info"
	if kept, _ := apply(t, cfg, typo); len(kept) != 1 {
		t.Fatal("typo dropped at the info floor")
	}
}

// A severity the parser could not place on the ladder — one a project's own
// inspection profile defined, or a platform name beyond the five — ranks with
// error, so no floor and no below: rule drops it. Ranked at the bottom, as it
// once was, a team's ERROR-equivalent severity was dropped by the default floor
// with no row, no name and nothing on stderr to say it had been.
func TestUnknownSeverityPassesEveryFloor(t *testing.T) {
	blocker := find("src/a.php", "blocker", "CustomInspection")
	for _, floor := range []string{"info", "weak-warning", "warning", "error"} {
		cfg := base
		cfg.Severity = floor
		if kept, _ := apply(t, cfg, blocker); len(kept) != 1 {
			t.Errorf("the %s floor dropped a severity it cannot rank", floor)
		}
	}
	cfg := base
	cfg.Ignore = []config.Rule{{Paths: []string{"src/"}, Below: "error"}}
	if kept, _ := apply(t, cfg, blocker); len(kept) != 1 {
		t.Error("a below: rule dropped a severity it cannot rank")
	}
	// Filtering it out still has to be possible — by what the finding is, since
	// nothing here can say how bad it is.
	cfg.Ignore = []config.Rule{{Inspections: []string{"CustomInspection"}}}
	if kept, _ := apply(t, cfg, blocker); len(kept) != 0 {
		t.Error("an inspections rule could not drop it either")
	}
}

// Vendored trees are dropped by a rule in the project's own file now, and the
// **/ that rule is written with is the whole of what makes it work: patterns
// are anchored at the project root, so the gitignore spelling — a bare
// vendor/ — leaves every nested vendor directory in the report. The built-in
// list that used to do this was the one thing here that was not root-anchored,
// which hid the trap; whoever writes the rule by hand now walks into it.
func TestNestedVendorNeedsADoublestar(t *testing.T) {
	cfg := base
	cfg.Ignore = []config.Rule{{Paths: []string{"**/vendor/", "**/*.min.js"}}}
	kept, dropped := apply(t, cfg,
		find("vendor/lib.php", "warning", "X"),
		find("docroot/vendor/lib.php", "warning", "X"),
		find("assets/app.min.js", "warning", "X"),
		find("src/a.php", "warning", "X"),
	)
	if len(kept) != 1 || kept[0].File != "src/a.php" || dropped != 3 {
		t.Fatalf("kept %v dropped %d", kept, dropped)
	}
	cfg.Ignore = []config.Rule{{Paths: []string{"vendor/"}}}
	if kept, _ := apply(t, cfg, find("docroot/vendor/lib.php", "warning", "X")); len(kept) != 1 {
		t.Error("a root-anchored vendor/ reached a nested directory")
	}
	// And with no rule at all, nothing about a path drops anything.
	if kept, _ := apply(t, base, find("vendor/lib.php", "warning", "X")); len(kept) != 1 {
		t.Error("a vendored path was dropped with no rule saying so")
	}
}

func TestRuleShapes(t *testing.T) {
	tests := []struct {
		name string
		rule config.Rule
		f    results.Finding
		drop bool
	}{
		{"paths only", config.Rule{Paths: []string{"openapi/js/"}}, find("openapi/js/redoc.js", "warning", "X"), true},
		{"paths only, elsewhere", config.Rule{Paths: []string{"openapi/js/"}}, find("src/a.php", "warning", "X"), false},
		{"paths+inspections both match", config.Rule{Paths: []string{"tests/"}, Inspections: []string{"DuplicatedCode"}}, find("tests/a.php", "warning", "DuplicatedCode"), true},
		{"paths+inspections wrong path", config.Rule{Paths: []string{"tests/"}, Inspections: []string{"DuplicatedCode"}}, find("src/a.php", "warning", "DuplicatedCode"), false},
		{"paths+inspections wrong inspection", config.Rule{Paths: []string{"tests/"}, Inspections: []string{"DuplicatedCode"}}, find("tests/a.php", "warning", "PhpUnused"), false},
		{"inspections glob", config.Rule{Inspections: []string{"Grazie*"}}, find("src/a.php", "warning", "GrazieInspection"), true},
		{"below in area", config.Rule{Paths: []string{"legacy/"}, Below: "warning"}, find("legacy/a.php", "weak-warning", "X"), true},
		{"below in area, at floor", config.Rule{Paths: []string{"legacy/"}, Below: "warning"}, find("legacy/a.php", "warning", "X"), false},
		{"below outside area", config.Rule{Paths: []string{"legacy/"}, Below: "warning"}, find("src/a.php", "weak-warning", "X"), false},
	}
	for _, tt := range tests {
		cfg := base
		cfg.Ignore = []config.Rule{tt.rule}
		kept, _ := apply(t, cfg, tt.f)
		if dropped := len(kept) == 0; dropped != tt.drop {
			t.Errorf("%s: dropped=%v, want %v", tt.name, dropped, tt.drop)
		}
	}
}

func TestAnyRuleDrops(t *testing.T) {
	cfg := base
	cfg.Ignore = []config.Rule{
		{Paths: []string{"nowhere/"}},
		{Inspections: []string{"PhpUnused"}},
	}
	if kept, _ := apply(t, cfg, find("src/a.php", "warning", "PhpUnused")); len(kept) != 0 {
		t.Fatal("second rule did not drop")
	}
}
