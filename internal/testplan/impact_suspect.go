package testplan

import (
	"path"
	"sort"
	"strings"
)

func isSuspectPathSegment(rel string) bool {
	norm := strings.ToLower(normalizeChange(rel))
	if norm == "" || norm == "." {
		return false
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == "e2e" || seg == "integration" {
			return true
		}
	}
	return false
}

func isGoSuspectNode(node GoGraphNode) bool {
	if !node.HasTests {
		return false
	}
	return isSuspectPathSegment(node.Dir) || node.DirectTestExec
}

// addGoAutoSuspectUnits force-includes non-cacheable suspect Go test packages
// (os/exec in TestImports/XTestImports or e2e/integration path segment) when
// running in unreviewed auto mode with production code changes. In multi-module
// repos, suspect inclusion is scoped to affectedModules (Q1: affected modules +
// reverse-dependent modules only).
func addGoAutoSuspectUnits(units map[string]*SelectedUnit, snap *GoGraphSnapshot, affectedModules map[string]bool) {
	if snap == nil {
		return
	}
	ids := make([]string, 0, len(snap.Nodes))
	for id := range snap.Nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		node := snap.Nodes[id]
		if !isGoSuspectNode(node) {
			continue
		}
		if len(affectedModules) > 0 && !affectedModules[node.ModuleDir] {
			continue
		}
		upsertUnit(units, id, node.ModuleDir, "auto-suspect", false)
	}
}

func isPythonSuspectFile(rel string, oldSnap, newSnap *PythonGraphSnapshot) bool {
	if isSuspectPathSegment(rel) {
		return true
	}
	if newSnap != nil {
		if node, ok := newSnap.Nodes[rel]; ok && node.SubprocessRisk {
			return true
		}
	}
	if oldSnap != nil {
		if node, ok := oldSnap.Nodes[rel]; ok && node.SubprocessRisk {
			return true
		}
	}
	return false
}

// addPythonAutoSuspectUnits force-includes non-cacheable suspect Python test
// files (subprocess/os.system/os.popen or e2e/integration path segment) when
// running in unreviewed auto mode with production code changes.
func addPythonAutoSuspectUnits(units map[string]*SelectedUnit, oldSnap, newSnap *PythonGraphSnapshot) {
	if newSnap == nil {
		return
	}
	for _, tf := range newSnap.TestFiles {
		if isPythonSuspectFile(tf, oldSnap, newSnap) {
			upsertPythonUnit(units, tf, "auto-suspect", false, false)
		}
	}
}

func isNodeTestFile(rel string) bool {
	norm := strings.ToLower(normalizeChange(rel))
	for _, seg := range strings.Split(norm, "/") {
		if seg == "__tests__" {
			return true
		}
	}
	base := path.Base(norm)
	for _, suffix := range []string{".test.js", ".test.jsx", ".test.ts", ".test.tsx", ".test.mjs", ".test.cjs", ".test.mts", ".test.cts", ".spec.js", ".spec.jsx", ".spec.ts", ".spec.tsx", ".spec.mjs", ".spec.cjs", ".spec.mts", ".spec.cts"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

// addNodeAutoSuspectUnits force-includes non-cacheable suspect Node test files
// (e2e/integration path segment) when running in unreviewed auto mode with
// production code changes.
func addNodeAutoSuspectUnits(units map[string]*SelectedUnit, knownTestFiles []string) {
	for _, raw := range knownTestFiles {
		norm, ok := safeNodeRelativePath(raw)
		if !ok || !isSuspectPathSegment(norm) {
			continue
		}
		upsertNodeUnit(units, norm, "auto-suspect")
	}
}
