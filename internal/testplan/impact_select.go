package testplan

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// ImpactAdapter is the consumer-side seam for future language-native impact selectors.
type ImpactAdapter interface {
	Name() string
	SelectUnits(changes []TreeChange) ([]SelectedUnit, string, bool)
}

// SelectedUnit represents one executable test unit. SubTests is reserved for
// future function-level selection (always nil in V1); partial-function passes
// must never write whole-package cache entries.
type SelectedUnit struct {
	ID        string
	ModuleDir string
	Argv      []string
	SubTests  []string
	Reason    string
	Cacheable bool
	// TreeBoundCache covers explicitly declared non-import dependencies.
	TreeBoundCache bool
}

// TreeChange describes one changed file between the baseline tree and the current worktree.
type TreeChange struct {
	Status string
	Path   string
}

// ImpactTriggerRule maps matching changed paths to explicit non-import targets/packages or a full run.
type ImpactTriggerRule struct {
	Name      string
	Paths     []string
	Packages  []string
	Targets   []string
	All       bool
	Cacheable bool
}

// GoImpactInput carries all facts needed for a pure, fail-closed Go impact decision.
type GoImpactInput struct {
	Changes          []TreeChange
	ChangeOK         bool
	OldGraph         *GoGraphSnapshot
	NewGraph         *GoGraphSnapshot
	NewGraphError    string
	SharedPaths      []string
	Triggers         []ImpactTriggerRule
	AlwaysRun        []string
	LastFailedUnits  []string
	MaxAffectedRatio float64
	AutoMode         bool
	Matcher          PathMatcher
}

// ImpactDecision is the deterministic output of SelectGoImpact.
type ImpactDecision struct {
	Fallback        bool
	FallbackReason  string
	Units           []SelectedUnit
	TotalTestable   int
	MatchedTriggers []string
}

func impactFallback(reason string) ImpactDecision {
	return ImpactDecision{Fallback: true, FallbackReason: reason}
}

var nativeSourceExts = map[string]bool{
	".c": true, ".h": true, ".cc": true, ".cpp": true, ".cxx": true,
	".hh": true, ".hpp": true, ".s": true, ".S": true, ".syso": true,
}

func isNativeSourceFile(path string) bool {
	return nativeSourceExts[filepath.Ext(path)]
}

type graphFileIndex struct {
	codeOwners    map[string]string
	testOwners    map[string]string
	cgoOwners     map[string]string
	ignoredOwners map[string]string
	invalidOwners map[string]string
	dirOwners     []dirOwner
}

type dirOwner struct {
	dir string
	pkg string
}

func indexGraphFiles(snap *GoGraphSnapshot) graphFileIndex {
	idx := graphFileIndex{
		codeOwners:    make(map[string]string),
		testOwners:    make(map[string]string),
		cgoOwners:     make(map[string]string),
		ignoredOwners: make(map[string]string),
		invalidOwners: make(map[string]string),
	}
	for id, node := range snap.Nodes {
		for _, f := range node.CodeFiles {
			idx.codeOwners[f] = id
		}
		for _, f := range node.TestFiles {
			idx.testOwners[f] = id
		}
		for _, f := range node.CgoFiles {
			idx.cgoOwners[f] = id
		}
		for _, f := range node.IgnoredGoFiles {
			idx.ignoredOwners[f] = id
		}
		for _, f := range node.InvalidGoFiles {
			idx.invalidOwners[f] = id
		}
		idx.dirOwners = append(idx.dirOwners, dirOwner{dir: node.Dir, pkg: id})
	}
	// Longest directory first so nested packages win testdata/ ownership.
	sort.Slice(idx.dirOwners, func(i, j int) bool {
		if len(idx.dirOwners[i].dir) != len(idx.dirOwners[j].dir) {
			return len(idx.dirOwners[i].dir) > len(idx.dirOwners[j].dir)
		}
		return idx.dirOwners[i].dir < idx.dirOwners[j].dir
	})
	return idx
}

func (idx graphFileIndex) testdataOwner(path string) (string, bool) {
	for _, entry := range idx.dirOwners {
		prefix := "testdata/"
		if entry.dir != "." && entry.dir != "" {
			prefix = entry.dir + "/testdata/"
		}
		if strings.HasPrefix(path, prefix) {
			return entry.pkg, true
		}
	}
	return "", false
}

func addReverseEdge(graph map[string]map[string]bool, dep, dependent string) {
	if dep == "" || dependent == "" || dep == dependent {
		return
	}
	if graph[dep] == nil {
		graph[dep] = make(map[string]bool)
	}
	graph[dep][dependent] = true
}

func mergeReverseGraphs(oldSnap, newSnap *GoGraphSnapshot) (codeReverse, testReverse map[string]map[string]bool) {
	codeReverse = make(map[string]map[string]bool)
	testReverse = make(map[string]map[string]bool)
	addSnap := func(snap *GoGraphSnapshot) {
		if snap == nil {
			return
		}
		for id, node := range snap.Nodes {
			for _, dep := range node.Imports {
				addReverseEdge(codeReverse, graphPackage(dep), id)
			}
			for _, dep := range node.Deps {
				addReverseEdge(codeReverse, graphPackage(dep), id)
			}
			for _, dep := range node.TestImports {
				addReverseEdge(testReverse, graphPackage(dep), id)
			}
			for _, dep := range node.XTestImports {
				addReverseEdge(testReverse, graphPackage(dep), id)
			}
		}
	}
	addSnap(oldSnap)
	addSnap(newSnap)
	return codeReverse, testReverse
}

func resolveUnitID(pattern string, snap *GoGraphSnapshot) string {
	if strings.TrimSpace(pattern) == "" {
		return ""
	}
	if _, ok := snap.Nodes[pattern]; ok {
		return pattern
	}
	dir := normalizeChange(strings.TrimSuffix(pattern, "/"))
	if dir == "" {
		dir = "."
	}
	for id, node := range snap.Nodes {
		if node.Dir == dir {
			return id
		}
	}
	return pattern
}

func isGoManifestPath(path string) bool {
	switch filepath.Base(path) {
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		return true
	default:
		return false
	}
}

func goUnitArgv(id, moduleDir string) []string {
	if moduleDir != "" {
		return []string{"go", "-C", moduleDir, "test", "-json", "-count=1", id}
	}
	return []string{"go", "test", "-json", "-count=1", id}
}

func upsertUnit(units map[string]*SelectedUnit, id, moduleDir, reason string, cacheable bool) {
	existing := units[id]
	if existing == nil {
		units[id] = &SelectedUnit{
			ID:        id,
			ModuleDir: moduleDir,
			Argv:      goUnitArgv(id, moduleDir),
			Reason:    reason,
			Cacheable: cacheable,
		}
		return
	}
	if !cacheable {
		existing.Cacheable = false
	}
	if reason != "" && !strings.Contains(existing.Reason, reason) {
		existing.Reason += "; " + reason
	}
}

// SelectGoImpact computes the minimal fail-closed Go test selection over
// old_graph ∪ new_graph plus explicit triggers, always_run, and last_failed_units.
func SelectGoImpact(input GoImpactInput) ImpactDecision {
	if !input.ChangeOK {
		return impactFallback("cannot confirm changed paths")
	}
	if len(input.Changes) == 0 {
		return impactFallback("no changed paths")
	}
	if input.OldGraph == nil || len(input.OldGraph.Nodes) == 0 {
		return impactFallback("missing verified baseline dependency graph")
	}
	if input.NewGraph == nil || len(input.NewGraph.Nodes) == 0 {
		reason := input.NewGraphError
		if reason == "" {
			reason = "missing current dependency graph"
		}
		return impactFallback(reason)
	}

	matcher := input.Matcher
	if matcher == nil {
		matcher = &globPathMatcher{}
	}
	shared := make([]string, 0, len(DefaultSharedPaths)+len(input.SharedPaths))
	shared = append(shared, DefaultSharedPaths...)
	shared = append(shared, input.SharedPaths...)

	index := indexGraphFiles(input.NewGraph)
	codeSeeds := make(map[string]string)
	testSeeds := make(map[string]string)
	matchedTriggers := make(map[string]bool)
	triggerUnits := make([]struct {
		id        string
		reason    string
		cacheable bool
	}, 0)

	for _, change := range input.Changes {
		path := normalizeChange(change.Path)
		if path == "" {
			return impactFallback("empty changed path")
		}
		status := strings.ToUpper(strings.TrimSpace(change.Status))
		if strings.HasPrefix(status, "D") {
			return impactFallback("deleted file changed: " + path)
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			return impactFallback("renamed/copied file changed: " + path)
		}
		if isGoManifestPath(path) || matchesAny(matcher, shared, path) {
			return impactFallback("shared path changed: " + path)
		}
		if isNativeSourceFile(path) {
			return impactFallback("cgo/native file changed: " + path)
		}
		for _, trig := range input.Triggers {
			if !matchesAny(matcher, trig.Paths, path) {
				continue
			}
			if trig.All {
				return impactFallback("trigger matched full suite: " + trig.Name)
			}
			matchedTriggers[trig.Name] = true
			for _, pkg := range triggerTargets(trig) {
				triggerUnits = append(triggerUnits, struct {
					id        string
					reason    string
					cacheable bool
				}{
					id:        resolveUnitID(pkg, input.NewGraph),
					reason:    "trigger:" + trig.Name,
					cacheable: trig.Cacheable,
				})
			}
		}

		if _, ok := index.ignoredOwners[path]; ok {
			return impactFallback("ignored Go file changed (build tag): " + path)
		}
		if _, ok := index.invalidOwners[path]; ok {
			return impactFallback("invalid Go file changed: " + path)
		}
		if _, ok := index.cgoOwners[path]; ok {
			return impactFallback("cgo file changed: " + path)
		}
		if owner, ok := index.codeOwners[path]; ok {
			codeSeeds[owner] = "code change"
			continue
		}
		if owner, ok := index.testOwners[path]; ok {
			if _, exists := testSeeds[owner]; !exists {
				testSeeds[owner] = "test-only change"
			}
			continue
		}
		if owner, ok := index.testdataOwner(path); ok {
			if _, exists := testSeeds[owner]; !exists {
				testSeeds[owner] = "testdata change"
			}
			continue
		}
		return impactFallback("unowned file changed: " + path)
	}

	codeReverse, testReverse := mergeReverseGraphs(input.OldGraph, input.NewGraph)
	codeAffected := make(map[string]bool)
	queue := make([]string, 0, len(codeSeeds))
	for pkg := range codeSeeds {
		codeAffected[pkg] = true
		queue = append(queue, pkg)
	}
	sort.Strings(queue)
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		deps := make([]string, 0, len(codeReverse[current]))
		for dep := range codeReverse[current] {
			deps = append(deps, dep)
		}
		sort.Strings(deps)
		for _, dep := range deps {
			if !codeAffected[dep] {
				codeAffected[dep] = true
				queue = append(queue, dep)
			}
		}
	}

	units := make(map[string]*SelectedUnit)
	affectedModules := make(map[string]bool)
	for pkg := range codeAffected {
		if node, ok := input.NewGraph.Nodes[pkg]; ok {
			affectedModules[node.ModuleDir] = true
		} else if node, ok := input.OldGraph.Nodes[pkg]; ok {
			affectedModules[node.ModuleDir] = true
		}
		node, ok := input.NewGraph.Nodes[pkg]
		if !ok || !node.HasTests {
			continue
		}
		reason := codeSeeds[pkg]
		if reason == "" {
			reason = "reverse dependency"
		}
		upsertUnit(units, pkg, node.ModuleDir, reason, true)
	}
	for pkg := range codeAffected {
		for dep := range testReverse[pkg] {
			node, ok := input.NewGraph.Nodes[dep]
			if !ok || !node.HasTests {
				continue
			}
			affectedModules[node.ModuleDir] = true
			upsertUnit(units, dep, node.ModuleDir, "reverse test dependency of "+pkg, true)
		}
	}
	for pkg, reason := range testSeeds {
		node, ok := input.NewGraph.Nodes[pkg]
		if !ok || !node.HasTests {
			continue
		}
		upsertUnit(units, pkg, node.ModuleDir, reason, true)
	}
	for _, tu := range triggerUnits {
		node, ok := input.NewGraph.Nodes[tu.id]
		if !ok || !node.HasTests {
			return impactFallback(fmt.Sprintf("%s package %q does not resolve to a testable package", tu.reason, tu.id))
		}
		upsertUnit(units, tu.id, node.ModuleDir, tu.reason, tu.cacheable)
	}
	for _, pkg := range input.AlwaysRun {
		id := resolveUnitID(pkg, input.NewGraph)
		node, ok := input.NewGraph.Nodes[id]
		if !ok || !node.HasTests {
			return impactFallback(fmt.Sprintf("always_run package %q does not resolve to a testable package", pkg))
		}
		upsertUnit(units, id, node.ModuleDir, "always_run", false)
	}
	for _, pkg := range input.LastFailedUnits {
		id := resolveUnitID(pkg, input.NewGraph)
		node, ok := input.NewGraph.Nodes[id]
		if !ok || !node.HasTests {
			return impactFallback(fmt.Sprintf("last failed unit %q no longer exists or has no tests", pkg))
		}
		upsertUnit(units, id, node.ModuleDir, "last_failed", false)
	}

	if input.AutoMode && len(codeSeeds) > 0 {
		addGoAutoSuspectUnits(units, input.NewGraph, affectedModules)
	}
	markTreeBoundTriggerUnits(units, input.Triggers, input.NewGraph)

	totalTestable := 0
	for _, node := range input.NewGraph.Nodes {
		if node.HasTests {
			totalTestable++
		}
	}
	if totalTestable == 0 {
		return impactFallback("no testable packages in dependency graph")
	}
	if len(units) == 0 {
		return impactFallback("no testable packages selected")
	}
	maxRatio := input.MaxAffectedRatio
	if maxRatio <= 0 || maxRatio > 1 {
		maxRatio = 0.6
	}
	if float64(len(units))/float64(totalTestable) > maxRatio {
		return impactFallback(fmt.Sprintf(
			"affected ratio %.2f exceeds max_affected_ratio %.2f (%d/%d)",
			float64(len(units))/float64(totalTestable), maxRatio, len(units), totalTestable,
		))
	}

	selected := make([]SelectedUnit, 0, len(units))
	for _, u := range units {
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
		TotalTestable:   totalTestable,
		MatchedTriggers: triggers,
	}
}
