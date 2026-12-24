package testplan

import (
	"path/filepath"
	"sort"
	"strings"
)

// GoImpactPackage is the narrow projection of the Go list native JSON stream.
type GoImpactPackage struct {
	ImportPath, Dir, Name, ForTest               string
	Module                                       *GoImpactModule
	Imports, TestImports, XTestImports           []string
	GoFiles, CgoFiles, TestGoFiles, XTestGoFiles []string
	Error                                        any
	DepsErrors                                   []any
}
type GoImpactModule struct{ Main bool }

func graphPackage(path string) string {
	return strings.SplitN(path, " [", 2)[0]
}

// GoImpactCandidates estimates the reverse import closure of known current
// files. An unknown file or malformed graph never means an empty selection.
// The caller must not use this current-only closure as verified test coverage.
func GoImpactCandidates(root string, packages []GoImpactPackage, changes []string) ([]string, bool) {
	owners := map[string]string{}
	reverse := map[string]map[string]bool{}
	for _, pkg := range packages {
		if pkg.Error != nil || len(pkg.DepsErrors) != 0 {
			return nil, false
		}
		if pkg.Module == nil || !pkg.Module.Main {
			continue
		}
		local, err := filepath.Rel(root, pkg.Dir)
		if err != nil || local == ".." || strings.HasPrefix(local, ".."+string(filepath.Separator)) {
			continue
		}
		name := graphPackage(pkg.ImportPath)
		if pkg.ForTest != "" && (name == pkg.ForTest || name == pkg.ForTest+"_test") {
			name = pkg.ForTest
		}
		if name == "" || (pkg.ForTest == "" && pkg.Name == "main" && strings.HasSuffix(name, ".test")) {
			continue
		}
		for _, files := range [][]string{pkg.GoFiles, pkg.CgoFiles, pkg.TestGoFiles, pkg.XTestGoFiles} {
			for _, file := range files {
				if filepath.Base(file) != file {
					continue
				} // generated absolute test files
				key := filepath.ToSlash(filepath.Join(local, file))
				if previous, ok := owners[key]; ok && previous != name {
					return nil, false
				}
				owners[key] = name
			}
		}
		for _, imports := range [][]string{pkg.Imports, pkg.TestImports, pkg.XTestImports} {
			for _, imported := range imports {
				dep := graphPackage(imported)
				if reverse[dep] == nil {
					reverse[dep] = map[string]bool{}
				}
				reverse[dep][name] = true
			}
		}
	}
	if len(owners) == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	queue := []string{}
	for _, changed := range changes {
		name, ok := owners[changed]
		if !ok {
			return nil, false
		}
		if !seen[name] {
			seen[name] = true
			queue = append(queue, name)
		}
	}
	for i := 0; i < len(queue); i++ {
		for dependent := range reverse[queue[i]] {
			if !seen[dependent] {
				seen[dependent] = true
				queue = append(queue, dependent)
			}
		}
	}
	sort.Strings(queue)
	return queue, true
}
