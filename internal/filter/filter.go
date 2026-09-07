// Package filter applies the config to parsed findings.
package filter

import (
	"github.com/Chi-teck/ij-inspect/internal/config"
	"github.com/Chi-teck/ij-inspect/internal/results"
)

// Apply returns the findings the config keeps and the number it drops.
// A finding is dropped when it matches any ignore rule; within one rule,
// every key present must match. Spelling kinds rank level with info, so the
// severity floor decides them like any other finding; a severity off the
// ladder altogether — one a project's own inspection profile defined — ranks
// with error and so passes every floor there is, since results.Rank will not
// guess a finding into silence.
func Apply(set results.Set, cfg config.Config) (kept []results.Finding, dropped int) {
	for _, f := range set.Findings {
		if keep(f, cfg) {
			kept = append(kept, f)
		} else {
			dropped++
		}
	}
	return kept, dropped
}

func keep(f results.Finding, cfg config.Config) bool {
	if results.Rank(f.Severity) < results.Rank(cfg.Severity) {
		return false
	}
	if cfg.DefaultIgnores && matchAny(config.DefaultIgnorePaths, f.File) {
		return false
	}
	for _, r := range cfg.Ignore {
		if matches(r, f) {
			return false
		}
	}
	return true
}

func matches(r config.Rule, f results.Finding) bool {
	if len(r.Paths) > 0 && !matchAny(r.Paths, f.File) {
		return false
	}
	if len(r.Inspections) > 0 && !matchAnyName(r.Inspections, f.Inspection) {
		return false
	}
	if r.Below != "" && results.Rank(f.Severity) >= results.Rank(r.Below) {
		return false
	}
	return true
}

func matchAny(patterns []string, relpath string) bool {
	for _, p := range patterns {
		if config.MatchPath(p, relpath) {
			return true
		}
	}
	return false
}

func matchAnyName(patterns []string, name string) bool {
	for _, p := range patterns {
		if config.MatchName(p, name) {
			return true
		}
	}
	return false
}
