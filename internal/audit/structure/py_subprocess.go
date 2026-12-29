package structure

import (
	"sort"
	"strings"

	"github.com/ludo-technologies/grove/python/ast"
)

// DetectSubprocessRisks scans a parsed Python AST for subprocess spawning
// constructs (subprocess imports, os.system, os.popen) used by the Auto-Suspect
// guard to keep process-executing tests non-cacheable in auto mode.
func DetectSubprocessRisks(tree *ast.Module) []string {
	if tree == nil {
		return nil
	}
	found := make(map[string]bool)
	walkPreOrder(tree, func(node ast.Node) {
		switch typed := node.(type) {
		case *ast.Import:
			for _, alias := range typed.Names {
				if alias.Name == "subprocess" || strings.HasPrefix(alias.Name, "subprocess.") {
					found["subprocess"] = true
				}
			}
		case *ast.ImportFrom:
			if typed.Module == "subprocess" || strings.HasPrefix(typed.Module, "subprocess.") {
				found["subprocess"] = true
			}
			if typed.Module == "os" {
				for _, alias := range typed.Names {
					switch alias.Name {
					case "system", "popen":
						found["os."+alias.Name] = true
					}
				}
			}
		case *ast.Call:
			if attr, ok := typed.Func.(*ast.Attribute); ok {
				if owner, ok := attr.Value.(*ast.Name); ok && owner.Id == "os" {
					switch attr.Attr {
					case "system", "popen":
						found["os."+attr.Attr] = true
					}
				}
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
