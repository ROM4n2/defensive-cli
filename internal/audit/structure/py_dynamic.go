package structure

import (
	"sort"
	"strings"

	"github.com/ludo-technologies/grove/python/ast"
)

// DetectDynamicImportRisks scans a parsed Python AST for constructs that break
// static import-graph completeness (ADR-0007 Option 2A): importlib imports,
// __import__, exec/eval builtin calls, and pytest_plugins declarations.
func DetectDynamicImportRisks(tree *ast.Module) []string {
	if tree == nil {
		return nil
	}
	found := make(map[string]bool)
	walkPreOrder(tree, func(node ast.Node) {
		switch typed := node.(type) {
		case *ast.Import:
			for _, alias := range typed.Names {
				if alias.Name == "importlib" || strings.HasPrefix(alias.Name, "importlib.") {
					found["importlib"] = true
				}
			}
		case *ast.ImportFrom:
			if typed.Module == "importlib" || strings.HasPrefix(typed.Module, "importlib.") {
				found["importlib"] = true
			}
			if typed.Module == "builtins" {
				for _, alias := range typed.Names {
					switch alias.Name {
					case "__import__", "exec", "eval":
						found[alias.Name] = true
					}
				}
			}
		case *ast.Call:
			switch fn := typed.Func.(type) {
			case *ast.Name:
				switch fn.Id {
				case "__import__", "exec", "eval":
					found[fn.Id] = true
				}
			case *ast.Attribute:
				if owner, ok := fn.Value.(*ast.Name); ok && owner.Id == "builtins" {
					switch fn.Attr {
					case "__import__", "exec", "eval":
						found[fn.Attr] = true
					}
				}
			}
		case *ast.Assign:
			for _, target := range typed.Targets {
				if name, ok := target.(*ast.Name); ok && name.Id == "pytest_plugins" {
					found["pytest_plugins"] = true
				}
			}
		case *ast.AnnAssign:
			if name, ok := typed.Target.(*ast.Name); ok && name.Id == "pytest_plugins" {
				found["pytest_plugins"] = true
			}
		}
	})
	if len(found) == 0 {
		return nil
	}
	risks := make([]string, 0, len(found))
	for risk := range found {
		risks = append(risks, risk)
	}
	sort.Strings(risks)
	return risks
}
