package testplan

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// GoTarget is the normalized package invocation for a Go test target.
type GoTarget struct {
	Label     string
	ModuleArg string
	ModuleDir string
	IsFile    bool
}

// GoPlanTarget normalizes a Go target and maps it to the nearest enclosing Go module.
func GoPlanTarget(root, target, base string) (GoTarget, error) {
	if err := validateTargetSyntax(target); err != nil {
		return GoTarget{}, err
	}
	raw := strings.ReplaceAll(target, `\`, `/`)
	trimmed := strings.TrimRight(raw, "/")
	if trimmed == "" {
		trimmed = "/"
	}
	recursive := false
	fsPart := trimmed
	switch {
	case trimmed == "..." || trimmed == "./...":
		recursive = true
		fsPart = "."
	case strings.HasSuffix(trimmed, "/..."):
		recursive = true
		fsPart = strings.TrimSuffix(trimmed, "/...")
		if fsPart == "" {
			fsPart = "/"
		}
	default:
		fsPart = trimmed
	}
	candidate, rel, err := resolveRepoTarget(root, target, fsPart, base)
	if err != nil {
		return GoTarget{}, err
	}
	rootResolved := resolve(root)
	info, err := os.Stat(candidate)
	if err != nil {
		return GoTarget{}, &TargetError{
			Message: fmt.Sprintf("target %s does not exist relative to %s", pyRepr(target), rootResolved),
			Hint:    targetHint,
		}
	}
	packageDir := candidate
	isFile := !info.IsDir()
	if info.IsDir() {
		// Directory target: packageDir stays the target directory.
	} else {
		if recursive {
			return GoTarget{}, &TargetError{
				Message: fmt.Sprintf("target %s is not a directory", pyRepr(target)),
				Hint:    "pass a directory with `/...`, e.g. `dfs-cli run internal/memory/...`.",
			}
		}
		if strings.HasSuffix(strings.ToLower(candidate), ".go") {
			packageDir = filepath.Dir(candidate)
			rel = relPosix(rootResolved, packageDir)
		}
	}
	if rel == "." {
		if recursive {
			return GoTarget{Label: "./...", ModuleArg: "./...", ModuleDir: rootResolved, IsFile: isFile}, nil
		}
		return GoTarget{Label: ".", ModuleArg: ".", ModuleDir: rootResolved, IsFile: isFile}, nil
	}
	repoLabel := "./" + rel
	if recursive {
		repoLabel += "/..."
	}
	moduleDir := nearestGoModule(rootResolved, packageDir)
	if moduleDir == "" {
		return GoTarget{Label: repoLabel, ModuleArg: repoLabel, ModuleDir: rootResolved, IsFile: isFile}, nil
	}
	moduleRel, err := filepath.Rel(moduleDir, packageDir)
	if err != nil {
		return GoTarget{}, &TargetError{
			Message: fmt.Sprintf("target %s is not a valid Go package path", pyRepr(target)),
			Hint:    targetHint,
		}
	}
	moduleRelSlash := filepath.ToSlash(moduleRel)
	if moduleRelSlash == "." {
		if recursive {
			return GoTarget{Label: repoLabel, ModuleArg: "./...", ModuleDir: moduleDir, IsFile: isFile}, nil
		}
		return GoTarget{Label: repoLabel, ModuleArg: ".", ModuleDir: moduleDir, IsFile: isFile}, nil
	}
	moduleArg := "./" + moduleRelSlash
	if recursive {
		moduleArg += "/..."
	}
	return GoTarget{Label: repoLabel, ModuleArg: moduleArg, ModuleDir: moduleDir, IsFile: isFile}, nil
}

func nearestGoModule(root, start string) string {
	current := start
	if info, err := os.Stat(current); err == nil && !info.IsDir() {
		current = filepath.Dir(current)
	}
	for {
		if isRegularFile(filepath.Join(current, "go.mod")) {
			return current
		}
		parent := filepath.Dir(current)
		if current == root || parent == current {
			return ""
		}
		current = parent
	}
}

// GoTestArgv replaces the command's ./... token with the normalized target, else appends it.
func GoTestArgv(command []string, normalizedTarget string) []string {
	result := make([]string, 0, len(command)+1)
	replaced := false
	for _, token := range command {
		if token == "./..." {
			result = append(result, normalizedTarget)
			replaced = true
			continue
		}
		result = append(result, token)
	}
	if !replaced {
		result = append(result, normalizedTarget)
	}
	return result
}

// WithGoDir inserts `-C <module>` after the go executable when running a nested module.
func WithGoDir(argv []string, moduleDir, root string) []string {
	copied := append([]string(nil), argv...)
	if len(copied) == 0 || moduleDir == "" {
		return copied
	}
	if resolve(moduleDir) == resolve(root) {
		return copied
	}
	rel, err := filepath.Rel(resolve(root), resolve(moduleDir))
	if err != nil {
		return copied
	}
	result := make([]string, 0, len(copied)+2)
	result = append(result, copied[0], "-C", filepath.ToSlash(rel))
	result = append(result, copied[1:]...)
	return result
}

// GoModuleDirs returns the root module (when present) followed by sorted nested
// modules. When go.mod is absent at root but a regular non-symlink go.work
// exists, nested modules under root are still discovered.
func GoModuleDirs(root string) []string {
	rootResolved := resolve(root)
	hasRootMod := isRegularFile(filepath.Join(rootResolved, "go.mod"))
	hasRootWork := isRegularNonSymlink(filepath.Join(rootResolved, "go.work"))
	if !hasRootMod && !hasRootWork {
		return nil
	}
	modules := make([]string, 0)
	if hasRootMod {
		modules = append(modules, rootResolved)
	}
	nested := make([]string, 0)
	_ = filepath.WalkDir(rootResolved, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == rootResolved || !entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if _, ignored := goModuleIgnoreDirs[name]; ignored || strings.HasPrefix(name, ".") {
			return filepath.SkipDir
		}
		if isRegularFile(filepath.Join(path, "go.mod")) {
			nested = append(nested, path)
		}
		return nil
	})
	sort.Slice(nested, func(i, j int) bool {
		return relPosix(rootResolved, nested[i]) < relPosix(rootResolved, nested[j])
	})
	return append(modules, nested...)
}

func isRegularNonSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular()
}

var goModuleIgnoreDirs = map[string]struct{}{
	".git":          {},
	".venv":         {},
	"venv":          {},
	"node_modules":  {},
	"vendor":        {},
	"testdata":      {},
	"__pycache__":   {},
	".pytest_cache": {},
}

var scopedIgnoredParts = map[string]struct{}{
	"node_modules": {},
	"vendor":       {},
	"venv":         {},
	"env":          {},
	"__pycache__":  {},
	"dist":         {},
	"build":        {},
	"testdata":     {},
	"fixtures":     {},
	"__fixtures__": {},
	"tests":        {},
	"test":         {},
}

// IsScopedGoEntry admits a rootless repository only when the Go target sits in an eligible nested module.
func IsScopedGoEntry(root, label, moduleDir string) bool {
	rootResolved := resolve(root)
	moduleResolved := resolve(moduleDir)
	rel, err := filepath.Rel(rootResolved, moduleResolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if !eligiblePart(part) {
			return false
		}
	}
	manifest := filepath.Join(moduleResolved, "go.mod")
	info, err := os.Lstat(manifest)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false
	}
	dirPart := strings.TrimSuffix(label, "/...")
	dirPart = strings.TrimPrefix(dirPart, "./")
	if dirPart == "" {
		return false
	}
	targetInfo, err := os.Stat(filepath.Join(rootResolved, filepath.FromSlash(dirPart)))
	return err == nil && targetInfo.IsDir()
}

func eligiblePart(part string) bool {
	if part == "" || strings.HasPrefix(part, ".") {
		return false
	}
	_, ignored := scopedIgnoredParts[strings.ToLower(part)]
	return !ignored
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func relPosix(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}
