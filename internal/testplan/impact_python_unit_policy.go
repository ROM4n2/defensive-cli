package testplan

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// PythonUnitCachePolicyInput carries all facts needed to classify whether a
// single pytest test file may persist or reuse a UnitProof entry.
type PythonUnitCachePolicyInput struct {
	UnitID          string
	OldGraph        *PythonGraphSnapshot
	NewGraph        *PythonGraphSnapshot
	Triggers        []ImpactTriggerRule
	AlwaysRun       []string
	LastFailedUnits []string
	AutoMode        bool
}

// PythonUnitCachePolicy is the single-source cacheability decision for a
// pytest test file.
type PythonUnitCachePolicy struct {
	Cacheable      bool
	TreeBoundCache bool
	Reason         string
}

// CheckPythonGraphDynamicRisks returns the first dynamic import risk found in
// snap in deterministic path order.
func CheckPythonGraphDynamicRisks(snap *PythonGraphSnapshot) (string, bool) {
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

// IsRootLevelConftest reports whether rel is a repository- or suite-root
// conftest.py whose changes affect the whole pytest suite.
func IsRootLevelConftest(rel string) bool {
	return isRootLevelConftest(rel)
}

func isRootLevelConftest(rel string) bool {
	norm := normalizeChange(rel)
	if !isPythonConftest(norm) {
		return false
	}
	dir := path.Dir(norm)
	return dir == "." || dir == "tests" || dir == "test"
}

// EvaluatePythonUnitCachePolicy returns the canonical cacheability and
// tree-binding policy for a pytest test file, shared by SelectPythonImpact and
// targeted pytest write-through.
func EvaluatePythonUnitCachePolicy(in PythonUnitCachePolicyInput) PythonUnitCachePolicy {
	norm := normalizeChange(in.UnitID)
	if norm == "" || !isPythonTestFile(norm) {
		return PythonUnitCachePolicy{Cacheable: false, Reason: "not a python test file"}
	}
	if in.NewGraph != nil {
		if node, ok := in.NewGraph.Nodes[norm]; !ok || !node.IsTest {
			return PythonUnitCachePolicy{Cacheable: false, Reason: "unknown python test file"}
		}
	}
	for _, raw := range in.AlwaysRun {
		if normalizeChange(raw) == norm {
			return PythonUnitCachePolicy{Cacheable: false, Reason: "always_run"}
		}
	}
	for _, raw := range in.LastFailedUnits {
		if normalizeChange(raw) == norm {
			return PythonUnitCachePolicy{Cacheable: false, Reason: "last_failed"}
		}
	}
	if in.AutoMode && isPythonSuspectFile(norm, in.OldGraph, in.NewGraph) {
		return PythonUnitCachePolicy{Cacheable: false, Reason: "auto-suspect"}
	}
	treeBound := false
	for _, trig := range in.Triggers {
		if trig.All {
			continue
		}
		for _, target := range triggerTargets(trig) {
			if normalizeChange(target) != norm {
				continue
			}
			if !trig.Cacheable {
				return PythonUnitCachePolicy{Cacheable: false, Reason: "non-cacheable trigger:" + trig.Name}
			}
			treeBound = true
		}
	}
	return PythonUnitCachePolicy{
		Cacheable:      true,
		TreeBoundCache: treeBound,
	}
}

// PythonImpactDeltaDisqualifier checks whether any changed path between the
// baseline tree and the current worktree forces a full-suite fallback under
// pytest impact rules (deletions, renames/copies, shared paths, root
// conftest.py, all-suite triggers, or untriggered non-.py files).
func PythonImpactDeltaDisqualifier(changes []TreeChange, sharedPaths []string, triggers []ImpactTriggerRule) string {
	matcher := &globPathMatcher{}
	shared := make([]string, 0, len(DefaultSharedPaths)+len(PythonSharedPaths)+len(sharedPaths))
	shared = append(shared, DefaultSharedPaths...)
	shared = append(shared, PythonSharedPaths...)
	shared = append(shared, sharedPaths...)
	for _, change := range changes {
		norm := normalizeChange(change.Path)
		if norm == "" {
			return "empty changed path"
		}
		status := strings.ToUpper(strings.TrimSpace(change.Status))
		if strings.HasPrefix(status, "D") {
			return "deleted file changed: " + norm
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			return "renamed/copied file changed: " + norm
		}
		if matchesAny(matcher, shared, norm) {
			return "shared path changed: " + norm
		}
		matchedTrig := false
		for _, trig := range triggers {
			if !matchesAny(matcher, trig.Paths, norm) {
				continue
			}
			if trig.All {
				return "trigger matched full suite: " + trig.Name
			}
			matchedTrig = true
		}
		if !strings.HasSuffix(norm, ".py") {
			if !matchedTrig {
				return "non-python file changed without trigger: " + norm
			}
			continue
		}
		if isRootLevelConftest(norm) {
			return "root conftest changed: " + norm
		}
	}
	return ""
}
