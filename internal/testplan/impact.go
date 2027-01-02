package testplan

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// GoImpactPackage is the narrow projection of the Go list native JSON stream.
type GoImpactPackage struct {
	ImportPath, Dir, Name, ForTest, ModuleDir    string
	Module                                       *GoImpactModule
	Imports, TestImports, XTestImports, Deps     []string
	GoFiles, CgoFiles, TestGoFiles, XTestGoFiles []string
	EmbedFiles, TestEmbedFiles, XTestEmbedFiles  []string
	IgnoredGoFiles, InvalidGoFiles               []string
	Error                                        any
	DepsErrors                                   []any
}
type GoImpactModule struct {
	Main bool
	Dir  string
}

func effectiveGoModuleDir(resolvedRoot string, pkg GoImpactPackage) string {
	if pkg.Module != nil && pkg.Module.Dir != "" {
		rel, err := filepath.Rel(resolvedRoot, resolve(pkg.Module.Dir))
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			slash := filepath.ToSlash(rel)
			if slash == "." {
				return ""
			}
			return slash
		}
	}
	return pkg.ModuleDir
}

// GoGraphNode is a normalized, repo-relative snapshot of one main-module Go package.
type GoGraphNode struct {
	ImportPath     string
	Dir            string
	ModuleDir      string
	HasTests       bool
	Imports        []string
	TestImports    []string
	XTestImports   []string
	Deps           []string
	CodeFiles      []string
	TestFiles      []string
	CgoFiles       []string
	IgnoredGoFiles []string
	InvalidGoFiles []string
	DirectTestExec bool
}

// GoGraphSnapshot holds the normalized dependency graph keyed by ImportPath.
type GoGraphSnapshot struct {
	Nodes map[string]GoGraphNode
}

func graphPackage(path string) string {
	return strings.SplitN(path, " [", 2)[0]
}

func sortedUnique(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

func relFiles(local string, files []string) []string {
	out := make([]string, 0, len(files))
	for _, file := range files {
		if file == "" || filepath.Base(file) != file {
			continue
		}
		out = append(out, normalizeChange(filepath.ToSlash(filepath.Join(local, file))))
	}
	return out
}

func relEmbedFiles(local string, files []string) []string {
	out := make([]string, 0, len(files))
	for _, file := range files {
		if file == "" || filepath.IsAbs(file) {
			continue
		}
		slash := filepath.ToSlash(file)
		escaped := false
		for _, seg := range strings.Split(slash, "/") {
			if seg == ".." {
				escaped = true
				break
			}
		}
		if escaped {
			continue
		}
		out = append(out, normalizeChange(filepath.ToSlash(filepath.Join(local, filepath.FromSlash(slash)))))
	}
	return out
}

// BuildGoGraphSnapshot converts a go list -deps -test -json stream into a normalized
// snapshot of main-module packages. Any package/deps error or overlapping file
// ownership fails closed with an explicit reason.
func BuildGoGraphSnapshot(root string, packages []GoImpactPackage) (GoGraphSnapshot, string, bool) {
	resolvedRoot := resolve(root)
	nodes := make(map[string]*GoGraphNode)
	ensureNode := func(importPath string) *GoGraphNode {
		node := nodes[importPath]
		if node == nil {
			node = &GoGraphNode{ImportPath: importPath}
			nodes[importPath] = node
		}
		return node
	}
	owners := make(map[string]string)
	registerFiles := func(owner string, files []string) (string, bool) {
		for _, file := range files {
			if prev, ok := owners[file]; ok && prev != owner {
				return fmt.Sprintf("overlapping file ownership for %s (%s vs %s)", file, prev, owner), false
			}
			owners[file] = owner
		}
		return "", true
	}
	plainSeen := make(map[string]bool)
	variantPkgs := make(map[string]GoImpactPackage)
	variantOrder := make([]string, 0)

	for _, pkg := range packages {
		if pkg.Error != nil {
			return GoGraphSnapshot{}, fmt.Sprintf("package error in %s", graphPackage(pkg.ImportPath)), false
		}
		if len(pkg.DepsErrors) != 0 {
			return GoGraphSnapshot{}, fmt.Sprintf("deps error in %s", graphPackage(pkg.ImportPath)), false
		}
		if pkg.Module == nil || !pkg.Module.Main {
			continue
		}
		local, err := filepath.Rel(resolvedRoot, resolve(pkg.Dir))
		if err != nil || local == ".." || strings.HasPrefix(local, ".."+string(filepath.Separator)) {
			continue
		}
		modDir := effectiveGoModuleDir(resolvedRoot, pkg)
		localSlash := normalizeChange(filepath.ToSlash(local))
		rawName := graphPackage(pkg.ImportPath)
		if rawName == "" {
			continue
		}
		// Synthetic *.test main binary carries Deps for pkg's test binary.
		if pkg.ForTest == "" && pkg.Name == "main" && strings.HasSuffix(rawName, ".test") {
			target := strings.TrimSuffix(rawName, ".test")
			node := ensureNode(target)
			for _, dep := range pkg.Deps {
				node.TestImports = append(node.TestImports, graphPackage(dep))
			}
			continue
		}
		// Compiled-for-test variant of another package: attribute deps to ForTest,
		// and remember the variant in case single-package `go list -deps -test`
		// omitted the plain (non-ForTest) entry (e.g. pkg_test -> helper -> pkg).
		if pkg.ForTest != "" && rawName != pkg.ForTest && rawName != pkg.ForTest+"_test" {
			target := ensureNode(pkg.ForTest)
			for _, imp := range pkg.Imports {
				target.TestImports = append(target.TestImports, graphPackage(imp))
			}
			for _, dep := range pkg.Deps {
				target.TestImports = append(target.TestImports, graphPackage(dep))
			}
			if _, exists := variantPkgs[rawName]; !exists {
				variantPkgs[rawName] = pkg
				variantOrder = append(variantOrder, rawName)
			}
			continue
		}
		target := rawName
		isXTest := false
		isSelfTest := false
		if pkg.ForTest != "" && rawName == pkg.ForTest+"_test" {
			target = pkg.ForTest
			isXTest = true
		} else if pkg.ForTest != "" && rawName == pkg.ForTest {
			// Internal test compilation `<pkg> [<pkg>.test]` includes TestGoFiles'
			// imports/deps alongside production ones. Route them into TestImports so
			// production Imports/Deps stay identical between single-pkg and full lists.
			isSelfTest = true
		} else if pkg.ForTest == "" {
			plainSeen[target] = true
		}
		node := ensureNode(target)
		if node.Dir != "" && node.ModuleDir != modDir {
			return GoGraphSnapshot{}, fmt.Sprintf("duplicate import path across modules: %s", target), false
		}
		if node.Dir == "" {
			node.Dir = localSlash
			node.ModuleDir = modDir
		}
		if len(pkg.TestGoFiles) > 0 || len(pkg.XTestGoFiles) > 0 {
			node.HasTests = true
		}
		testFiles := append(relFiles(localSlash, pkg.TestGoFiles), relFiles(localSlash, pkg.XTestGoFiles)...)
		testFiles = append(testFiles, relEmbedFiles(localSlash, pkg.TestEmbedFiles)...)
		testFiles = append(testFiles, relEmbedFiles(localSlash, pkg.XTestEmbedFiles)...)
		var codeFiles []string
		if !isXTest {
			rawCode := append(relFiles(localSlash, pkg.GoFiles), relEmbedFiles(localSlash, pkg.EmbedFiles)...)
			if pkg.ForTest != "" && len(testFiles) > 0 {
				testSet := make(map[string]bool, len(testFiles))
				for _, tf := range testFiles {
					testSet[tf] = true
				}
				codeFiles = make([]string, 0, len(rawCode))
				for _, cf := range rawCode {
					if !testSet[cf] {
						codeFiles = append(codeFiles, cf)
					}
				}
			} else {
				codeFiles = rawCode
			}
		}
		cgoFiles := relFiles(localSlash, pkg.CgoFiles)
		ignoredFiles := relFiles(localSlash, pkg.IgnoredGoFiles)
		invalidFiles := relFiles(localSlash, pkg.InvalidGoFiles)
		if reason, ok := registerFiles(target, codeFiles); !ok {
			return GoGraphSnapshot{}, reason, false
		}
		if reason, ok := registerFiles(target, testFiles); !ok {
			return GoGraphSnapshot{}, reason, false
		}
		node.CodeFiles = append(node.CodeFiles, codeFiles...)
		node.TestFiles = append(node.TestFiles, testFiles...)
		node.CgoFiles = append(node.CgoFiles, cgoFiles...)
		node.IgnoredGoFiles = append(node.IgnoredGoFiles, ignoredFiles...)
		node.InvalidGoFiles = append(node.InvalidGoFiles, invalidFiles...)

		if isXTest {
			for _, imp := range pkg.Imports {
				g := graphPackage(imp)
				node.XTestImports = append(node.XTestImports, g)
				if g == "os/exec" {
					node.DirectTestExec = true
				}
			}
			for _, dep := range pkg.Deps {
				node.TestImports = append(node.TestImports, graphPackage(dep))
			}
		} else if isSelfTest {
			for _, imp := range pkg.Imports {
				node.TestImports = append(node.TestImports, graphPackage(imp))
			}
			for _, dep := range pkg.Deps {
				node.TestImports = append(node.TestImports, graphPackage(dep))
			}
		} else {
			for _, imp := range pkg.Imports {
				node.Imports = append(node.Imports, graphPackage(imp))
			}
			for _, dep := range pkg.Deps {
				node.Deps = append(node.Deps, graphPackage(dep))
			}
		}
		for _, imp := range pkg.TestImports {
			g := graphPackage(imp)
			node.TestImports = append(node.TestImports, g)
			if g == "os/exec" {
				node.DirectTestExec = true
			}
		}
		for _, imp := range pkg.XTestImports {
			g := graphPackage(imp)
			node.XTestImports = append(node.XTestImports, g)
			if g == "os/exec" {
				node.DirectTestExec = true
			}
		}
	}

	for _, rawName := range variantOrder {
		if plainSeen[rawName] {
			continue
		}
		pkg := variantPkgs[rawName]
		local, err := filepath.Rel(resolvedRoot, resolve(pkg.Dir))
		if err != nil || local == ".." || strings.HasPrefix(local, ".."+string(filepath.Separator)) {
			continue
		}
		localSlash := normalizeChange(filepath.ToSlash(local))
		modDir := effectiveGoModuleDir(resolvedRoot, pkg)
		node := ensureNode(rawName)
		if node.Dir != "" && node.ModuleDir != modDir {
			return GoGraphSnapshot{}, fmt.Sprintf("duplicate import path across modules: %s", rawName), false
		}
		if node.Dir == "" {
			node.Dir = localSlash
			node.ModuleDir = modDir
		}
		codeFiles := append(relFiles(localSlash, pkg.GoFiles), relEmbedFiles(localSlash, pkg.EmbedFiles)...)
		if reason, ok := registerFiles(rawName, codeFiles); !ok {
			return GoGraphSnapshot{}, reason, false
		}
		node.CodeFiles = append(node.CodeFiles, codeFiles...)
		node.CgoFiles = append(node.CgoFiles, relFiles(localSlash, pkg.CgoFiles)...)
		node.IgnoredGoFiles = append(node.IgnoredGoFiles, relFiles(localSlash, pkg.IgnoredGoFiles)...)
		node.InvalidGoFiles = append(node.InvalidGoFiles, relFiles(localSlash, pkg.InvalidGoFiles)...)
		for _, imp := range pkg.Imports {
			node.Imports = append(node.Imports, graphPackage(imp))
		}
		for _, dep := range pkg.Deps {
			node.Deps = append(node.Deps, graphPackage(dep))
		}
	}

	final := make(map[string]GoGraphNode, len(nodes))
	for id, node := range nodes {
		if node.Dir == "" {
			continue
		}
		node.Imports = sortedUnique(node.Imports)
		node.TestImports = sortedUnique(node.TestImports)
		node.XTestImports = sortedUnique(node.XTestImports)
		node.Deps = sortedUnique(node.Deps)
		node.CodeFiles = sortedUnique(node.CodeFiles)
		node.TestFiles = sortedUnique(node.TestFiles)
		node.CgoFiles = sortedUnique(node.CgoFiles)
		node.IgnoredGoFiles = sortedUnique(node.IgnoredGoFiles)
		node.InvalidGoFiles = sortedUnique(node.InvalidGoFiles)
		final[id] = *node
	}
	if len(final) == 0 {
		return GoGraphSnapshot{}, "empty main-module package graph", false
	}
	return GoGraphSnapshot{Nodes: final}, "", true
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
