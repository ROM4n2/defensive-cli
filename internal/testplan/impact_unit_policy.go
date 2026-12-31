package testplan

import "strings"

// GoUnitArgv returns the canonical uncached go test -json argv for one unit.
func GoUnitArgv(id, moduleDir string) []string {
	return goUnitArgv(id, moduleDir)
}

// GoUnitCachePolicyInput carries all facts needed to classify whether a single
// Go test package may persist or reuse a UnitProof entry.
type GoUnitCachePolicyInput struct {
	UnitID          string
	Node            GoGraphNode
	Snap            *GoGraphSnapshot
	Triggers        []ImpactTriggerRule
	AlwaysRun       []string
	LastFailedUnits []string
	AutoMode        bool
}

// GoUnitCachePolicy is the single-source cacheability decision for a Go unit.
type GoUnitCachePolicy struct {
	Cacheable      bool
	TreeBoundCache bool
	Reason         string
}

func matchesGoUnitRef(pattern, unitID string, node GoGraphNode, snap *GoGraphSnapshot) bool {
	trimmed := strings.TrimSpace(pattern)
	if trimmed == "" {
		return false
	}
	if trimmed == unitID {
		return true
	}
	if snap != nil && resolveUnitID(trimmed, snap) == unitID {
		return true
	}
	dir := normalizeChange(strings.TrimSuffix(trimmed, "/"))
	if dir == "" {
		dir = "."
	}
	nodeDir := normalizeChange(node.Dir)
	if nodeDir == "" {
		nodeDir = "."
	}
	return dir == nodeDir
}

// EvaluateGoUnitCachePolicy returns the canonical cacheability and tree-binding
// policy for a Go test package, shared by SelectGoImpact and targeted write-through.
func EvaluateGoUnitCachePolicy(in GoUnitCachePolicyInput) GoUnitCachePolicy {
	if !in.Node.HasTests {
		return GoUnitCachePolicy{Cacheable: false, Reason: "no tests"}
	}
	for _, pattern := range in.AlwaysRun {
		if matchesGoUnitRef(pattern, in.UnitID, in.Node, in.Snap) {
			return GoUnitCachePolicy{Cacheable: false, Reason: "always_run"}
		}
	}
	for _, pattern := range in.LastFailedUnits {
		if matchesGoUnitRef(pattern, in.UnitID, in.Node, in.Snap) {
			return GoUnitCachePolicy{Cacheable: false, Reason: "last_failed"}
		}
	}
	if in.AutoMode && isGoSuspectNode(in.Node) {
		return GoUnitCachePolicy{Cacheable: false, Reason: "auto-suspect"}
	}
	treeBound := false
	for _, trig := range in.Triggers {
		if trig.All {
			continue
		}
		for _, pkg := range triggerTargets(trig) {
			if !matchesGoUnitRef(pkg, in.UnitID, in.Node, in.Snap) {
				continue
			}
			if !trig.Cacheable {
				return GoUnitCachePolicy{Cacheable: false, Reason: "non-cacheable trigger:" + trig.Name}
			}
			treeBound = true
		}
	}
	return GoUnitCachePolicy{
		Cacheable:      true,
		TreeBoundCache: treeBound,
	}
}

// GoImpactDeltaDisqualifier checks whether any changed path between the
// baseline tree and the current worktree forces a full-suite fallback under
// Go impact rules (deletions, renames/copies, Go manifests, shared paths,
// native C/asm sources, or all-suite triggers).
func GoImpactDeltaDisqualifier(changes []TreeChange, sharedPaths []string, triggers []ImpactTriggerRule) string {
	matcher := &globPathMatcher{}
	shared := make([]string, 0, len(DefaultSharedPaths)+len(sharedPaths))
	shared = append(shared, DefaultSharedPaths...)
	shared = append(shared, sharedPaths...)
	for _, change := range changes {
		path := normalizeChange(change.Path)
		if path == "" {
			return "empty changed path"
		}
		status := strings.ToUpper(strings.TrimSpace(change.Status))
		if strings.HasPrefix(status, "D") {
			return "deleted file changed: " + path
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			return "renamed/copied file changed: " + path
		}
		if isGoManifestPath(path) || matchesAny(matcher, shared, path) {
			return "shared path changed: " + path
		}
		if isNativeSourceFile(path) {
			return "cgo/native file changed: " + path
		}
		for _, trig := range triggers {
			if trig.All && matchesAny(matcher, trig.Paths, path) {
				return "trigger matched full suite: " + trig.Name
			}
		}
	}
	return ""
}
