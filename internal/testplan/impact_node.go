package testplan

import (
	"fmt"
	"sort"
	"strings"
)

// NodeSharedPaths always force a full Vitest/Jest run when modified.
var NodeSharedPaths = []string{
	"package.json",
	"**/package.json",
	"pnpm-workspace.yaml",
	"turbo.json",
	"nx.json",
	"lerna.json",
	"package-lock.json",
	"npm-shrinkwrap.json",
	"pnpm-lock.yaml",
	"yarn.lock",
	"bun.lock",
	"bun.lockb",
	"tsconfig.json",
	"**/tsconfig.json",
	"tsconfig.*.json",
	"**/tsconfig.*.json",
	"jsconfig.json",
	"**/jsconfig.json",
	"vitest.config.*",
	"**/vitest.config.*",
	"vitest.workspace.*",
	"**/vitest.workspace.*",
	"vite.config.*",
	"**/vite.config.*",
	"jest.config.*",
	"**/jest.config.*",
	"jest.setup.*",
	"**/jest.setup.*",
	"babel.config.*",
	"**/babel.config.*",
	".babelrc",
	".babelrc.*",
	"setupTests.*",
	"src/setupTests.*",
	"**/setupTests.*",
	".env",
	".env.*",
}

// NodeImpactInput carries all facts needed for a pure, fail-closed Vitest/Jest
// impact selection decision.
type NodeImpactInput struct {
	Adapter          string
	Changes          []TreeChange
	ChangeOK         bool
	RelatedFiles     []string
	RelatedOK        bool
	RelatedError     string
	TotalTestable    int
	KnownTestFiles   []string
	SharedPaths      []string
	Triggers         []ImpactTriggerRule
	AlwaysRun        []string
	LastFailedUnits  []string
	MaxAffectedRatio float64
	AutoMode         bool
	Matcher          PathMatcher
}

func safeNodeRelativePath(raw string) (string, bool) {
	path := normalizeChange(strings.TrimSpace(raw))
	if path == "" || strings.HasPrefix(path, "/") || (len(path) >= 2 && path[1] == ':') {
		return "", false
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == ".." {
			return "", false
		}
	}
	return path, true
}

func upsertNodeUnit(units map[string]*SelectedUnit, id, reason string) {
	existing := units[id]
	if existing == nil {
		// Black-box Node adapters do not expose full transitive file closures,
		// so every emitted Node unit is strictly non-cacheable (ADR-0007).
		units[id] = &SelectedUnit{
			ID:        id,
			Reason:    reason,
			Cacheable: false,
		}
		return
	}
	existing.Cacheable = false
	if reason != "" && !strings.Contains(existing.Reason, reason) {
		existing.Reason += "; " + reason
	}
}

// SelectNodeImpact computes a fail-closed Vitest/Jest file selection.
// Empty related lists, deletions/renames, shared config changes, unknown
// last-failed units, and ratio overflow all fall back to the full suite.
func SelectNodeImpact(input NodeImpactInput) ImpactDecision {
	if !input.ChangeOK {
		return impactFallback("cannot confirm changed paths")
	}
	if len(input.Changes) == 0 {
		return impactFallback("no changed paths")
	}
	if input.TotalTestable <= 0 {
		return impactFallback("no testable files in baseline")
	}
	matcher := input.Matcher
	if matcher == nil {
		matcher = &globPathMatcher{}
	}
	shared := make([]string, 0, len(DefaultSharedPaths)+len(NodeSharedPaths)+len(input.SharedPaths))
	shared = append(shared, DefaultSharedPaths...)
	shared = append(shared, NodeSharedPaths...)
	shared = append(shared, input.SharedPaths...)

	matchedTriggers := make(map[string]bool)
	hasProdChange := false
	type triggerTarget struct {
		target string
		reason string
	}
	triggerTargetsList := make([]triggerTarget, 0)

	for _, change := range input.Changes {
		path, ok := safeNodeRelativePath(change.Path)
		if !ok {
			return impactFallback("invalid changed path: " + change.Path)
		}
		status := strings.ToUpper(strings.TrimSpace(change.Status))
		if strings.HasPrefix(status, "D") {
			return impactFallback("deleted file changed: " + path)
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			return impactFallback("renamed/copied file changed: " + path)
		}
		if matchesAny(matcher, shared, path) {
			return impactFallback("shared path changed: " + path)
		}
		if !isNodeTestFile(path) {
			hasProdChange = true
		}
		for _, trig := range input.Triggers {
			if !matchesAny(matcher, trig.Paths, path) {
				continue
			}
			if trig.All {
				return impactFallback("trigger matched full suite: " + trig.Name)
			}
			matchedTriggers[trig.Name] = true
			for _, t := range triggerTargets(trig) {
				triggerTargetsList = append(triggerTargetsList, triggerTarget{target: t, reason: "trigger:" + trig.Name})
			}
		}
	}

	if !input.RelatedOK {
		reason := strings.TrimSpace(input.RelatedError)
		if reason == "" {
			reason = "related test probe failed"
		}
		return impactFallback(reason)
	}
	if len(input.RelatedFiles) == 0 {
		return impactFallback("related test list is empty")
	}

	known := make(map[string]bool, len(input.KnownTestFiles))
	for _, f := range input.KnownTestFiles {
		if norm, ok := safeNodeRelativePath(f); ok {
			known[norm] = true
		}
	}
	units := make(map[string]*SelectedUnit)
	for _, raw := range input.RelatedFiles {
		path, ok := safeNodeRelativePath(raw)
		if !ok {
			return impactFallback("invalid related test path: " + raw)
		}
		upsertNodeUnit(units, path, "related")
	}
	for _, tt := range triggerTargetsList {
		path, ok := safeNodeRelativePath(tt.target)
		if !ok {
			return impactFallback(fmt.Sprintf("%s target %q is not a valid relative path", tt.reason, tt.target))
		}
		if len(known) > 0 && !known[path] {
			if _, alreadyRelated := units[path]; !alreadyRelated {
				return impactFallback(fmt.Sprintf("%s target %q does not resolve to a known test file", tt.reason, tt.target))
			}
		}
		upsertNodeUnit(units, path, tt.reason)
	}
	for _, raw := range input.AlwaysRun {
		path, ok := safeNodeRelativePath(raw)
		if !ok {
			return impactFallback(fmt.Sprintf("always_run target %q is not a valid relative path", raw))
		}
		if len(known) > 0 && !known[path] {
			if _, alreadyRelated := units[path]; !alreadyRelated {
				return impactFallback(fmt.Sprintf("always_run target %q does not resolve to a known test file", raw))
			}
		}
		upsertNodeUnit(units, path, "always_run")
	}
	for _, raw := range input.LastFailedUnits {
		path, ok := safeNodeRelativePath(raw)
		if !ok {
			return impactFallback(fmt.Sprintf("last failed unit %q is not a valid relative path", raw))
		}
		if len(known) > 0 && !known[path] {
			if _, alreadyRelated := units[path]; !alreadyRelated {
				return impactFallback(fmt.Sprintf("last failed unit %q no longer exists", raw))
			}
		}
		upsertNodeUnit(units, path, "last_failed")
	}

	if input.AutoMode && hasProdChange {
		addNodeAutoSuspectUnits(units, input.KnownTestFiles)
	}

	if len(units) == 0 {
		return impactFallback("no testable files selected")
	}
	maxRatio := input.MaxAffectedRatio
	if maxRatio <= 0 || maxRatio > 1 {
		maxRatio = 0.6
	}
	if float64(len(units))/float64(input.TotalTestable) > maxRatio {
		return impactFallback(fmt.Sprintf(
			"affected ratio %.2f exceeds max_affected_ratio %.2f (%d/%d)",
			float64(len(units))/float64(input.TotalTestable), maxRatio, len(units), input.TotalTestable,
		))
	}

	selected := make([]SelectedUnit, 0, len(units))
	for _, u := range units {
		u.Cacheable = false
		selected = append(selected, *u)
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].ID < selected[j].ID })

	triggers := make([]string, 0, len(matchedTriggers))
	for name := range matchedTriggers {
		triggers = append(triggers, name)
	}
	sort.Strings(triggers)

	return ImpactDecision{
		Units:           selected,
		TotalTestable:   input.TotalTestable,
		MatchedTriggers: triggers,
	}
}
