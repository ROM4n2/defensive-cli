package config

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

// GoWorkMode describes how the current GOWORK environment interacts with a repo.
type GoWorkMode int

const (
	GoWorkModeAuto GoWorkMode = iota
	GoWorkModeOff
	GoWorkModeCustom
)

const (
	// CustomGoWorkEnvReason is the fail-closed fallback reason for custom GOWORK values.
	CustomGoWorkEnvReason = "custom GOWORK env requires full suite"
	goWorkMaxWalkDirs     = 4096
)

var goWorkIgnoreDirs = map[string]struct{}{
	".git":          {},
	".venv":         {},
	"venv":          {},
	"node_modules":  {},
	"vendor":        {},
	"testdata":      {},
	"__pycache__":   {},
	".pytest_cache": {},
}

// SameResolvedPath compares two cleaned/resolved filesystem paths respecting OS case rules.
func SameResolvedPath(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func resolveAbsNoErr(path string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", false
	}
	return filepath.Clean(abs), true
}

func isBoundedRegularNoSymlink(dir *os.Root, name string) bool {
	info, err := dir.Lstat(name)
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular() && info.Size() <= MaxGoModScanBytes
}

func readBoundedRegularNoSymlink(dir *os.Root, name string) ([]byte, bool) {
	if !isBoundedRegularNoSymlink(dir, name) {
		return nil, false
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, MaxGoModScanBytes+1))
	return body, err == nil && len(body) <= MaxGoModScanBytes
}

func goWorkHasDirective(data []byte) bool {
	if len(data) == 0 || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return false
	}
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		stripped, ok := stripGoModLineComment(line)
		if !ok || strings.Contains(stripped, "/*") {
			return false
		}
		trimmed := strings.TrimLeft(stripped, " \t")
		if trimmed == "" {
			continue
		}
		tok := goModFirstToken(trimmed)
		if tok == "go" && len(strings.Fields(trimmed)) >= 2 {
			return true
		}
		if tok == "use" {
			return true
		}
	}
	return false
}

// GoWorkEnvState inspects GOWORK against root/go.work without executing Go.
func GoWorkEnvState(root string) (GoWorkMode, string) {
	raw := strings.TrimSpace(os.Getenv("GOWORK"))
	if raw == "" || strings.EqualFold(raw, "auto") {
		return GoWorkModeAuto, ""
	}
	if strings.EqualFold(raw, "off") {
		return GoWorkModeOff, ""
	}
	dir, err := os.OpenRoot(root)
	if err == nil {
		defer dir.Close()
		if isBoundedRegularNoSymlink(dir, "go.work") {
			rootWork, okRoot := resolveAbsNoErr(filepath.Join(root, "go.work"))
			envWork, okEnv := resolveAbsNoErr(raw)
			if okRoot && okEnv && SameResolvedPath(envWork, rootWork) {
				return GoWorkModeAuto, ""
			}
		}
	}
	return GoWorkModeCustom, CustomGoWorkEnvReason
}

func hasInRepoGoMod(root string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	visited := 0
	found := false
	_ = filepath.WalkDir(rootAbs, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == rootAbs {
			return nil
		}
		if entry.IsDir() {
			visited++
			if visited > goWorkMaxWalkDirs {
				return filepath.SkipAll
			}
			name := entry.Name()
			if _, ignored := goWorkIgnoreDirs[name]; ignored || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() != "go.mod" || entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		info, statErr := entry.Info()
		if statErr == nil && info.Size() <= MaxGoModScanBytes {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func hasValidGoWorkInRoot(root string, dir *os.Root) bool {
	mode, _ := GoWorkEnvState(root)
	if mode == GoWorkModeOff {
		return false
	}
	body, ok := readBoundedRegularNoSymlink(dir, "go.work")
	if !ok || !goWorkHasDirective(body) {
		return false
	}
	if isBoundedRegularNoSymlink(dir, "go.mod") {
		return true
	}
	return hasInRepoGoMod(root)
}

// HasValidGoWork reports whether root has a bounded regular non-symlink go.work
// with a Go/use directive and at least one in-repo bounded regular go.mod,
// unless GOWORK=off disables workspace mode.
func HasValidGoWork(root string) bool {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer dir.Close()
	return hasValidGoWorkInRoot(root, dir)
}

// HasGoProjectRoot reports whether root contains a bounded regular non-symlink
// go.mod or a valid go.work workspace (respecting GOWORK=off).
func HasGoProjectRoot(root string) bool {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer dir.Close()
	if isBoundedRegularNoSymlink(dir, "go.mod") {
		return true
	}
	return hasValidGoWorkInRoot(root, dir)
}
