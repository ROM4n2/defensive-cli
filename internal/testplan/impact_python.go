package testplan

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// PythonSharedPaths always force a full pytest run when modified.
var PythonSharedPaths = []string{
	"pyproject.toml",
	"pytest.ini",
	"setup.cfg",
	"setup.py",
	"tox.ini",
	"uv.lock",
	"poetry.lock",
	"Pipfile",
	"Pipfile.lock",
	"requirements.txt",
	"requirements*.txt",
	"requirements/*.txt",
	"constraints*.txt",
	".python-version",
	"sitecustomize.py",
	"usercustomize.py",
	".env",
	".env.*",
}

// PythonImpactInput carries all facts for a pure, fail-closed pytest impact decision.
type PythonImpactInput struct {
	Changes          []TreeChange
	ChangeOK         bool
	OldGraph         *PythonGraphSnapshot
	NewGraph         *PythonGraphSnapshot
	NewGraphError    string
	SharedPaths      []string
	Triggers         []ImpactTriggerRule
	AlwaysRun        []string
	LastFailedUnits  []string
	MaxAffectedRatio float64
	AutoMode         bool
	Matcher          PathMatcher
}

func isRootLevelConftest(rel string) bool {
	norm := normalizeChange(rel)
	if !isPythonConftest(norm) {
		return false
	}
	dir := path.Dir(norm)
	return dir == "." || dir == "tests" || dir == "test"
}

func upsertPythonUnit(units map[string]*SelectedUnit, id, reason string, cacheable, treeBound bool) {
	existing := units[id]
	if existing == nil {
		units[id] = &SelectedUnit{
			ID:             id,
			Reason:         reason,
			Cacheable:      cacheable,
			TreeBoundCache: treeBound,
		}
		return
	}
	if !cacheable {
		existing.Cacheable = false
		existing.TreeBoundCache = false
	} else if treeBound {
		existing.TreeBoundCache = true
	}
	if reason != "" && !strings.Contains(existing.Reason, reason) {
		existing.Reason += "; " + reason
	}
}

func checkGraphDynamicRisks(snap *PythonGraphSnapshot) (string, bool) {
	if snap == nil {
		return "", false
	}
	paths := make([]string, 0, len(snap.Nodes))
	for p := range snap.Nodes {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if risks := snap.Nodes[p].DynamicRisks; len(risks) > 0 {
			return fmt.Sprintf("dynamic import risk (%s) in %s", strings.Join(risks, ","), p), true
		}
	}
	return "", false
}

// SelectPythonImpact computes a fail-closed pytest test-file selection over
// old_graph U new_graph. Dynamic import risks, syntax errors, root conftest
// changes, deletions/renames, shared config changes, untriggered non-.py
// assets, unknown last-failed units, and ratio overflow all fall back full.
func SelectPythonImpact(input PythonImpactInput) ImpactDecision {
	if !input.ChangeOK {
		return impactFallback("cannot confirm changed paths")
	}
	if len(input.Changes) == 0 {
		return impactFallback("no changed paths")
	}
	if input.OldGraph == nil || len(input.OldGraph.Nodes) == 0 {
		return impactFallback("missing baseline python graph")
	}
	if input.NewGraph == nil || len(input.NewGraph.Nodes) == 0 {
		reason := strings.TrimSpace(input.NewGraphError)
		if reason == "" {
			reason = "cannot build current python graph"
		}
		return impactFallback(reason)
	}
	if input.NewGraph.TotalTestable <= 0 {
		return impactFallback("no testable python files in current graph")
	}
	if reason, risky := checkGraphDynamicRisks(input.OldGraph); risky {
		return impactFallback(reason)
	}
	if reason, risky := checkGraphDynamicRisks(input.NewGraph); risky {
		return impactFallback(reason)
	}

	matcher := input.Matcher
	if matcher == nil {
		matcher = &globPathMatcher{}
	}
	shared := make([]string, 0, len(DefaultSharedPaths)+len(PythonSharedPaths)+len(input.SharedPaths))
	shared = append(shared, DefaultSharedPaths...)
	shared = append(shared, PythonSharedPaths...)
	shared = append(shared, input.SharedPaths...)

	// Build union reverse-dependency adjacency over module names -> importing files.
	revDeps := make(map[string]map[string]bool)
	addGraph := func(snap *PythonGraphSnapshot) {
		for file, node := range snap.Nodes {
			for _, depMod := range node.Imports {
				if revDeps[depMod] == nil {
					revDeps[depMod] = make(map[string]bool)
				}
				revDeps[depMod][file] = true
			}
		}
	}
	addGraph(input.OldGraph)
	addGraph(input.NewGraph)

	seedModules := make([]string, 0)
	hasProdChange := false
	selected := make(map[string]*SelectedUnit)
	matchedTriggers := make(map[string]bool)

	knownTests := make(map[string]bool, len(input.NewGraph.TestFiles))
	for _, tf := range input.NewGraph.TestFiles {
		knownTests[tf] = true
	}

	for _, change := range input.Changes {
		norm := normalizeChange(change.Path)
		if norm == "" {
			return impactFallback("empty changed path")
		}
		status := strings.ToUpper(strings.TrimSpace(change.Status))
		if strings.HasPrefix(status, "D") {
			return impactFallback("deleted file changed: " + norm)
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			return impactFallback("renamed/copied file changed: " + norm)
		}
		if matchesAny(matcher, shared, norm) {
			return impactFallback("shared path changed: " + norm)
		}

		matchedTrig := false
		for _, trig := range input.Triggers {
			if !matchesAny(matcher, trig.Paths, norm) {
				continue
			}
			if trig.All {
				return impactFallback("trigger matched full suite: " + trig.Name)
			}
			matchedTrig = true
			matchedTriggers[trig.Name] = true
			for _, target := range triggerTargets(trig) {
				targetNorm := normalizeChange(target)
				if !knownTests[targetNorm] {
					return impactFallback(fmt.Sprintf("trigger %q target %q is not a known python test file", trig.Name, target))
				}
				upsertPythonUnit(selected, targetNorm, "trigger:"+trig.Name, trig.Cacheable, trig.Cacheable)
			}
		}

		if !strings.HasSuffix(norm, ".py") {
			if !matchedTrig {
				return impactFallback("non-python file changed without trigger: " + norm)
			}
			continue
		}

		if isRootLevelConftest(norm) {
			return impactFallback("root conftest changed: " + norm)
		}
		if isPythonConftest(norm) {
			prefix := path.Dir(norm) + "/"
			for _, tf := range input.NewGraph.TestFiles {
				if strings.HasPrefix(tf, prefix) {
					upsertPythonUnit(selected, tf, "conftest:"+norm, true, false)
				}
			}
		}

		if knownTests[norm] {
			upsertPythonUnit(selected, norm, "changed", true, false)
		} else if !isPythonTestFile(norm) && !isPythonConftest(norm) {
			hasProdChange = true
		}
		newNode, inNew := input.NewGraph.Nodes[norm]
		oldNode, inOld := input.OldGraph.Nodes[norm]
		if !inNew && !inOld {
			return impactFallback("unowned python file changed: " + norm)
		}
		if inNew && newNode.Module != "" {
			seedModules = append(seedModules, newNode.Module)
		}
		if inOld && oldNode.Module != "" {
			seedModules = append(seedModules, oldNode.Module)
		}
	}

	// BFS reverse reachability over union module graph.
	visitedMods := make(map[string]bool)
	visitedFiles := make(map[string]bool)
	queue := append([]string(nil), seedModules...)
	for i := 0; i < len(queue); i++ {
		mod := queue[i]
		if visitedMods[mod] {
			continue
		}
		visitedMods[mod] = true
		for impFile := range revDeps[mod] {
			if visitedFiles[impFile] {
				continue
			}
			visitedFiles[impFile] = true
			if knownTests[impFile] {
				upsertPythonUnit(selected, impFile, "dep:"+mod, true, false)
			} else if isPythonConftest(impFile) {
				if isRootLevelConftest(impFile) {
					return impactFallback("root conftest depends on changed module: " + impFile)
				}
				prefix := path.Dir(impFile) + "/"
				for _, tf := range input.NewGraph.TestFiles {
					if strings.HasPrefix(tf, prefix) {
						upsertPythonUnit(selected, tf, "conftest:"+impFile, true, false)
					}
				}
			}
			if node, ok := input.NewGraph.Nodes[impFile]; ok && node.Module != "" && !visitedMods[node.Module] {
				queue = append(queue, node.Module)
			}
			if node, ok := input.OldGraph.Nodes[impFile]; ok && node.Module != "" && !visitedMods[node.Module] {
				queue = append(queue, node.Module)
			}
		}
	}

	for _, raw := range input.AlwaysRun {
		norm := normalizeChange(raw)
		if !knownTests[norm] {
			return impactFallback(fmt.Sprintf("always_run target %q is not a known python test file", raw))
		}
		upsertPythonUnit(selected, norm, "always_run", false, false)
	}
	for _, raw := range input.LastFailedUnits {
		norm := normalizeChange(raw)
		if !knownTests[norm] {
			return impactFallback(fmt.Sprintf("last failed unit %q no longer exists", raw))
		}
		upsertPythonUnit(selected, norm, "last_failed", false, false)
	}

	if input.AutoMode && hasProdChange {
		addPythonAutoSuspectUnits(selected, input.OldGraph, input.NewGraph)
	}

	if len(selected) == 0 {
		return impactFallback("no testable python files affected")
	}

	maxRatio := input.MaxAffectedRatio
	if maxRatio <= 0 || maxRatio > 1 {
		maxRatio = 0.6
	}
	if float64(len(selected))/float64(input.NewGraph.TotalTestable) > maxRatio {
		return impactFallback(fmt.Sprintf(
			"affected ratio %.2f exceeds max_affected_ratio %.2f (%d/%d)",
			float64(len(selected))/float64(input.NewGraph.TotalTestable), maxRatio, len(selected), input.NewGraph.TotalTestable,
		))
	}

	units := make([]SelectedUnit, 0, len(selected))
	for _, u := range selected {
		units = append(units, *u)
	}
	sort.Slice(units, func(i, j int) bool { return units[i].ID < units[j].ID })

	triggers := make([]string, 0, len(matchedTriggers))
	for name := range matchedTriggers {
		triggers = append(triggers, name)
	}
	sort.Strings(triggers)

	return ImpactDecision{
		Units:           units,
		TotalTestable:   input.NewGraph.TotalTestable,
		MatchedTriggers: triggers,
	}
}
