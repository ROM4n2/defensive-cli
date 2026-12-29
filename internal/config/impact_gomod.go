package config

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const MaxGoModScanBytes = 1 << 20 // 1 MiB bounded read-only scan

// HasGoModReplaceDirective reports whether the go.mod at path may contain a
// replace directive (single-line or block) or cannot be scanned unambiguously
// within bounds. Returning true instructs the caller to invoke native
// `go mod edit -json` for full fidelity.
func HasGoModReplaceDirective(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return true
	}
	if info.Size() > MaxGoModScanBytes {
		return true
	}
	file, err := os.Open(path)
	if err != nil {
		return true
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxGoModScanBytes+1))
	if err != nil || len(data) > MaxGoModScanBytes {
		return true
	}
	return GoModMayHaveReplace(data)
}

// GoModMayHaveReplace scans bounded go.mod bytes conservatively for replace directives.
func GoModMayHaveReplace(data []byte) bool {
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return true
	}
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		stripped, ok := stripGoModLineComment(line)
		if !ok || strings.Contains(stripped, "/*") {
			return true
		}
		trimmed := strings.TrimLeft(stripped, " \t")
		if trimmed == "" {
			continue
		}
		if goModFirstToken(trimmed) == "replace" {
			return true
		}
	}
	return false
}

func stripGoModLineComment(line string) (string, bool) {
	inQuote := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inQuote {
			if ch == '\\' {
				if i+1 >= len(line) {
					return "", false
				}
				i++
				continue
			}
			if ch == '"' {
				inQuote = false
			}
			continue
		}
		if ch == '`' {
			return "", false
		}
		if ch == '"' {
			inQuote = true
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			return line[:i], true
		}
	}
	if inQuote {
		return "", false
	}
	return line, true
}

func goModFirstToken(trimmed string) string {
	end := strings.IndexAny(trimmed, " \t()\"=")
	if end < 0 {
		return trimmed
	}
	return trimmed[:end]
}

// PrepareGoImpactModuleForDir copies bounded regular manifests for moduleDir
// (strictly inside root) into scratch so offline `go list -modfile` never
// mutates repository files. It returns needsReplaceRewrite=true when the
// module's go.mod may contain replace directives requiring caller validation
// and in-scratch path rewriting.
func PrepareGoImpactModuleForDir(root, moduleDir, scratch string) (needsReplaceRewrite bool, ok bool) {
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		return false, false
	}
	defer rootDir.Close()
	if markerPresent(rootDir, "go.work") {
		return false, false
	}
	if markerPresent(rootDir, ConfigFileName) {
		if _, ok := readInspectManifest(rootDir, ConfigFileName); !ok {
			return false, false
		}
		cfg, err := Load(root)
		if err != nil || (!slices.Equal(cfg.TestCommand, []string{"go", "test", "./..."}) && !slices.Equal(cfg.TestCommand, []string{"go", "test", "-count=1", "./..."})) {
			return false, false
		}
	}

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false, false
	}
	resolvedRoot, err = filepath.Abs(resolvedRoot)
	if err != nil {
		return false, false
	}
	resolvedMod, err := filepath.EvalSymlinks(moduleDir)
	if err != nil {
		return false, false
	}
	resolvedMod, err = filepath.Abs(resolvedMod)
	if err != nil {
		return false, false
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedMod)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, false
	}

	modRoot, err := os.OpenRoot(resolvedMod)
	if err != nil {
		return false, false
	}
	defer modRoot.Close()
	mod, ok := readInspectManifest(modRoot, "go.mod")
	if !ok || !hasGoModuleDirective(mod) {
		return false, false
	}
	if err := os.WriteFile(filepath.Join(scratch, "go.mod"), mod, 0o600); err != nil {
		return false, false
	}
	if markerPresent(modRoot, "go.sum") {
		sum, ok := readInspectManifest(modRoot, "go.sum")
		if !ok || os.WriteFile(filepath.Join(scratch, "go.sum"), sum, 0o600) != nil {
			return false, false
		}
	}
	return GoModMayHaveReplace(mod), true
}
