package structure

import (
	"sort"
	"strings"

	"github.com/ludo-technologies/grove/python/ast"
)

func moduleName(rel string) string {
	parts := strings.Split(rel, "/")
	last := parts[len(parts)-1]
	last = strings.TrimSuffix(last, ".py")
	parts[len(parts)-1] = last
	if len(parts) > 0 && parts[len(parts)-1] == "__init__" {
		parts = parts[:len(parts)-1]
	}
	return strings.Join(parts, ".")
}

// ResolveImports returns the known internal modules imported by mod.
func ResolveImports(mod string, tree *ast.Module, known map[string]bool) map[string]bool {
	return resolveImports(mod, false, tree, known, false)
}

// ResolvePackageImports resolves known internal modules imported by mod while
// distinguishing package __init__.py files (isPackage=true) from regular
// modules and failing closed when relative imports climb above the root package.
func ResolvePackageImports(mod string, isPackage bool, tree *ast.Module, known map[string]bool) map[string]bool {
	return resolveImports(mod, isPackage, tree, known, true)
}

func resolveImports(mod string, isPackage bool, tree *ast.Module, known map[string]bool, strictRelative bool) map[string]bool {
	targets := make(map[string]bool)
	consider := func(candidate string) {
		if candidate != "" && candidate != mod && known[candidate] {
			targets[candidate] = true
		}
	}
	walkPreOrder(tree, func(node ast.Node) {
		switch typed := node.(type) {
		case *ast.Import:
			for _, alias := range typed.Names {
				parts := strings.Split(alias.Name, ".")
				for i := 1; i <= len(parts); i++ {
					consider(strings.Join(parts[:i], "."))
				}
			}
		case *ast.ImportFrom:
			base := typed.Module
			if typed.Level > 0 {
				pkg := ""
				if isPackage {
					pkg = mod
				} else if index := strings.LastIndex(mod, "."); index >= 0 {
					pkg = mod[:index]
				}
				pkgParts := make([]string, 0)
				if pkg != "" {
					pkgParts = strings.Split(pkg, ".")
				}
				up := typed.Level - 1
				if strictRelative && up >= len(pkgParts) {
					return
				}
				if up > 0 && up <= len(pkgParts) {
					pkgParts = pkgParts[:len(pkgParts)-up]
				}
				if base != "" {
					base = strings.Join(append(append([]string{}, pkgParts...), base), ".")
				} else {
					base = strings.Join(pkgParts, ".")
				}
			}
			if strictRelative && base != "" {
				parts := strings.Split(base, ".")
				for i := 1; i <= len(parts); i++ {
					consider(strings.Join(parts[:i], "."))
				}
			} else {
				consider(base)
			}
			for _, alias := range typed.Names {
				if alias.Name != "*" {
					if base != "" {
						consider(base + "." + alias.Name)
					} else {
						consider(alias.Name)
					}
				}
			}
		}
	})
	return targets
}

// FindCycles returns sorted strongly connected components of size > 1.
func FindCycles(graph map[string]map[string]bool) [][]string {
	index := make(map[string]int)
	low := make(map[string]int)
	onStack := make(map[string]bool)
	stack := make([]string, 0)
	result := make([][]string, 0)
	counter := 0
	var strongconnect func(string)
	strongconnect = func(node string) {
		index[node] = counter
		low[node] = counter
		counter++
		stack = append(stack, node)
		onStack[node] = true
		neighbors := make([]string, 0, len(graph[node]))
		for next := range graph[node] {
			neighbors = append(neighbors, next)
		}
		sort.Strings(neighbors)
		for _, next := range neighbors {
			if _, seen := index[next]; !seen {
				strongconnect(next)
				if low[next] < low[node] {
					low[node] = low[next]
				}
			} else if onStack[next] {
				if index[next] < low[node] {
					low[node] = index[next]
				}
			}
		}
		if low[node] == index[node] {
			component := make([]string, 0)
			for {
				last := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[last] = false
				component = append(component, last)
				if last == node {
					break
				}
			}
			if len(component) > 1 {
				sort.Strings(component)
				result = append(result, component)
			}
		}
	}
	nodes := make([]string, 0, len(graph))
	for node := range graph {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		if _, seen := index[node]; !seen {
			strongconnect(node)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return lessStringSlice(result[i], result[j])
	})
	return result
}

func lessStringSlice(a, b []string) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

func graphFindings(order []string, graph map[string]map[string]bool, relOf map[string]string, cfg Config, cycleEdges bool) []Finding {
	findings := make([]Finding, 0)
	maxFanout := cfg.Values["max_fanout"]
	for _, mod := range order {
		targets := graph[mod]
		if len(targets) > maxFanout {
			rel := relOf[mod]
			findings = append(findings, Finding{
				Tag:     "[FANOUT]",
				Subject: []string{rel},
				Detail:  rel + ": imports " + itoa(len(targets)) + " internal modules (> " + itoa(maxFanout) + "); split it or introduce a seam",
			})
		}
	}
	maxCycleLength := cfg.Values["max_cycle_length"]
	for _, component := range FindCycles(graph) {
		if maxCycleLength != 0 && len(component) > maxCycleLength {
			continue
		}
		if cycleEdges {
			members := make(map[string]bool, len(component))
			for _, mod := range component {
				members[mod] = true
			}
			for _, source := range component {
				targets := make([]string, 0)
				for target := range graph[source] {
					if members[target] {
						targets = append(targets, target)
					}
				}
				sort.Strings(targets)
				for _, target := range targets {
					src, dst := relOf[source], relOf[target]
					findings = append(findings, Finding{
						Tag:     "[CYCLE]",
						Subject: []string{src, dst},
						Detail:  src + " -> " + dst + " (cyclic import)",
					})
				}
			}
		} else {
			paths := make([]string, 0, len(component))
			for _, mod := range component {
				paths = append(paths, relOf[mod])
			}
			findings = append(findings, Finding{
				Tag:     "[CYCLE]",
				Subject: paths,
				Detail:  "import cycle among " + itoa(len(paths)) + " modules: " + strings.Join(paths, " <-> "),
			})
		}
	}
	return findings
}
