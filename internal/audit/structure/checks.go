package structure

import (
	"strconv"
	"strings"

	"github.com/ludo-technologies/grove/python/ast"
)

var exemptExportNames = map[string]bool{
	"main": true, "setup": true, "teardown_module": true, "teardown_function": true,
	"pytest_sessionstart": true, "pytest_sessionfinish": true, "pytest_collection_modifyitems": true,
	"pytest_configure": true, "pytest_unconfigure": true, "pytest_addoption": true,
}

var exemptExportPrefixes = []string{"pytest_", "test_", "visit_"}

var sourceRoots = map[string]bool{"src": true, "lib": true, "app": true}
var testRoots = map[string]bool{"tests": true, "test": true}

type publicSymbol struct {
	name string
	line int
}

func publicSymbols(tree *ast.Module) []publicSymbol {
	out := make([]publicSymbol, 0)
	for _, node := range tree.Body {
		switch typed := node.(type) {
		case *ast.FunctionDef:
			if exportedName(typed.Name) {
				out = append(out, publicSymbol{typed.Name, nodeLine(typed)})
			}
		case *ast.AsyncFunctionDef:
			if exportedName(typed.Name) {
				out = append(out, publicSymbol{typed.Name, nodeLine(typed)})
			}
		case *ast.ClassDef:
			if exportedName(typed.Name) {
				out = append(out, publicSymbol{typed.Name, nodeLine(typed)})
			}
		case *ast.Assign:
			if len(typed.Targets) == 1 {
				if target, ok := typed.Targets[0].(*ast.Name); ok && isUpperName(target.Id) && !strings.HasPrefix(target.Id, "_") {
					out = append(out, publicSymbol{target.Id, nodeLine(typed)})
				}
			}
		}
	}
	return out
}

func exportedName(name string) bool {
	if strings.HasPrefix(name, "_") || exemptExportNames[name] {
		return false
	}
	for _, prefix := range exemptExportPrefixes {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return true
}

func isUpperName(name string) bool {
	if name == "" {
		return false
	}
	return strings.ToUpper(name) == name && strings.ToLower(name) != name
}

func checkDeadExports(sources map[string]string, trees map[string]*ast.Module, relOf map[string]string, cfg Config) []Finding {
	limit := cfg.Values["max_dead_exports"]
	if limit < 0 {
		return nil
	}
	relList := sortedKeys(sources)
	parts := make([]string, 0, len(relList))
	for _, rel := range relList {
		if !testRoots[firstPart(rel)] {
			parts = append(parts, sources[rel])
		}
	}
	corpus := strings.Join(parts, "\n")
	failures := make([]Finding, 0)
	for _, mod := range sortedKeys(trees) {
		rel := relOf[mod]
		if testRoots[firstPart(rel)] {
			continue
		}
		for _, symbol := range publicSymbols(trees[mod]) {
			if strings.Count(corpus, symbol.name) > 1 {
				continue
			}
			failures = append(failures, Finding{
				Tag: "[DEAD]", Subject: []string{rel, symbol.name},
				Detail: rel + ":" + strconv.Itoa(symbol.line) + ": '" + symbol.name + "' is never referenced",
			})
		}
	}
	if len(failures) <= limit {
		return nil
	}
	return failures
}

func checkTestCoverage(sources map[string]string, moduleOrder []string, relOf map[string]string, cfg Config) []Finding {
	if cfg.Values["require_test_for_src"] <= 0 {
		return nil
	}
	testStems := make(map[string]bool)
	for _, rel := range sortedKeys(sources) {
		if !testRoots[firstPart(rel)] {
			continue
		}
		stem := pathStem(rel)
		testStems[stem] = true
		if strings.HasPrefix(stem, "test_") {
			testStems[strings.TrimPrefix(stem, "test_")] = true
		} else if strings.HasSuffix(stem, "_test") {
			testStems[strings.TrimSuffix(stem, "_test")] = true
		}
	}
	failures := make([]Finding, 0)
	for _, mod := range moduleOrder {
		rel := relOf[mod]
		if !sourceRoots[firstPart(rel)] {
			continue
		}
		stem := pathStem(rel)
		if stem == "__init__" || testStems[stem] {
			continue
		}
		failures = append(failures, Finding{
			Tag: "[TEST_GAP]", Subject: []string{rel},
			Detail: rel + ": no test file (expected tests/test_" + stem + ".py or tests/" + stem + "_test.py)",
		})
	}
	return failures
}

func checkDuplicates(trees map[string]*ast.Module, moduleOrder []string, relOf map[string]string, cfg Config) []Finding {
	minLines := cfg.Values["max_dup_lines"]
	if minLines <= 0 {
		return nil
	}
	type firstSeen struct {
		rel  string
		line int
	}
	seen := make(map[string]firstSeen)
	failures := make([]Finding, 0)
	for _, mod := range moduleOrder {
		rel := relOf[mod]
		shapes, order := functionShapes(trees[mod], minLines)
		for _, shape := range order {
			line := shapes[shape]
			first, exists := seen[shape]
			if !exists {
				seen[shape] = firstSeen{rel, line}
				continue
			}
			if isMirroredCopy(rel, first.rel) {
				continue
			}
			failures = append(failures, Finding{
				Tag: "[DUP]", Subject: []string{rel, shape},
				Detail: rel + ":" + strconv.Itoa(line) + ": function body duplicates " +
					first.rel + ":" + strconv.Itoa(first.line),
			})
		}
	}
	return failures
}

func isMirroredCopy(rel, other string) bool {
	a := strings.Split(rel, "/")
	b := strings.Split(other, "/")
	length := len(a)
	if len(b) < length {
		length = len(b)
	}
	if len(a) == len(b) {
		return false
	}
	for i := 1; i <= length; i++ {
		if a[len(a)-i] != b[len(b)-i] {
			return false
		}
	}
	return true
}

func firstPart(rel string) string {
	if index := strings.IndexByte(rel, '/'); index >= 0 {
		return rel[:index]
	}
	return rel
}

func pathStem(rel string) string {
	base := rel
	if index := strings.LastIndexByte(base, '/'); index >= 0 {
		base = base[index+1:]
	}
	if index := strings.LastIndexByte(base, '.'); index > 0 {
		return base[:index]
	}
	return base
}
