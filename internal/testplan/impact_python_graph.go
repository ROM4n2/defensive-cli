package testplan

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/audit/structure"
	"github.com/ludo-technologies/grove/python/ast"
)

// PythonGraphNode describes one parsed Python source file in the static import graph.
type PythonGraphNode struct {
	Path           string
	Module         string
	IsPackage      bool
	IsTest         bool
	IsConftest     bool
	Imports        []string
	DynamicRisks   []string
	SubprocessRisk bool
}

// PythonGraphSnapshot holds the normalized static import graph built from Grove ASTs.
type PythonGraphSnapshot struct {
	Nodes         map[string]PythonGraphNode
	TestFiles     []string
	TotalTestable int
}

var pythonSourceRoots = []string{"src/", "lib/", "app/"}

func detectStripPythonRoots(paths []string) map[string]bool {
	hasInit := make(map[string]bool, len(pythonSourceRoots))
	for _, rel := range paths {
		for _, prefix := range pythonSourceRoots {
			if rel == prefix+"__init__.py" {
				hasInit[prefix] = true
			}
		}
	}
	strip := make(map[string]bool, len(pythonSourceRoots))
	for _, prefix := range pythonSourceRoots {
		// Always strip src/ (PEP standard src-layout); only strip lib/ or app/
		// when they are not themselves Python packages containing __init__.py.
		if prefix == "src/" || !hasInit[prefix] {
			strip[prefix] = true
		}
	}
	return strip
}

func pythonModuleFromPath(rel string, stripRoots map[string]bool) (mod string, isPackage bool) {
	norm := normalizeChange(rel)
	for _, prefix := range pythonSourceRoots {
		if stripRoots[prefix] && strings.HasPrefix(norm, prefix) {
			norm = strings.TrimPrefix(norm, prefix)
			break
		}
	}
	norm = strings.TrimSuffix(norm, ".py")
	parts := strings.Split(norm, "/")
	if len(parts) > 0 && parts[len(parts)-1] == "__init__" {
		isPackage = true
		parts = parts[:len(parts)-1]
	}
	return strings.Join(parts, "."), isPackage
}

func isPythonTestFile(rel string) bool {
	base := path.Base(normalizeChange(rel))
	if !strings.HasSuffix(base, ".py") || base == "conftest.py" {
		return false
	}
	return strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py")
}

func isPythonConftest(rel string) bool {
	return path.Base(normalizeChange(rel)) == "conftest.py"
}

// BuildPythonGraphSnapshot parses all supplied Python files using the approved
// Grove AST parser and builds a normalized static import graph with dynamic
// import risk annotations. Any syntax error fails closed.
func BuildPythonGraphSnapshot(sources map[string][]byte) (PythonGraphSnapshot, string, bool) {
	if len(sources) == 0 {
		return PythonGraphSnapshot{}, "no python files found", false
	}
	paths := make([]string, 0, len(sources))
	for p := range sources {
		paths = append(paths, normalizeChange(p))
	}
	sort.Strings(paths)

	stripRoots := detectStripPythonRoots(paths)
	trees := make(map[string]*ast.Module, len(paths))
	nodes := make(map[string]PythonGraphNode, len(paths))
	known := make(map[string]bool, len(paths))
	testFiles := make([]string, 0)

	for _, rel := range paths {
		src := sources[rel]
		if src == nil {
			// Handle un-normalized caller key gracefully.
			for k, v := range sources {
				if normalizeChange(k) == rel {
					src = v
					break
				}
			}
		}
		tree, problem := structure.ParseSource(src)
		if problem != nil {
			return PythonGraphSnapshot{}, fmt.Sprintf("python syntax error in %s:%d: %s", rel, problem.Line, problem.Message), false
		}
		mod, isPkg := pythonModuleFromPath(rel, stripRoots)
		isTest := isPythonTestFile(rel)
		isConf := isPythonConftest(rel)
		risks := structure.DetectDynamicImportRisks(tree)
		subRisks := structure.DetectSubprocessRisks(tree)
		trees[rel] = tree
		nodes[rel] = PythonGraphNode{
			Path:           rel,
			Module:         mod,
			IsPackage:      isPkg,
			IsTest:         isTest,
			IsConftest:     isConf,
			DynamicRisks:   risks,
			SubprocessRisk: len(subRisks) > 0,
		}
		if mod != "" {
			known[mod] = true
		}
		if isTest {
			testFiles = append(testFiles, rel)
		}
	}

	for _, rel := range paths {
		node := nodes[rel]
		if node.Module == "" {
			continue
		}
		imported := structure.ResolvePackageImports(node.Module, node.IsPackage, trees[rel], known)
		if len(imported) > 0 {
			list := make([]string, 0, len(imported))
			for dep := range imported {
				list = append(list, dep)
			}
			sort.Strings(list)
			node.Imports = list
			nodes[rel] = node
		}
	}

	sort.Strings(testFiles)
	return PythonGraphSnapshot{
		Nodes:         nodes,
		TestFiles:     testFiles,
		TotalTestable: len(testFiles),
	}, "", true
}
