package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/gate"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

const (
	maxNodeManifestBytes = 256 * 1024
	nodeVersionTimeout   = 3 * time.Second
)

var nodeLockfiles = []string{
	"pnpm-lock.yaml",
	"package-lock.json",
	"npm-shrinkwrap.json",
	"yarn.lock",
	"bun.lock",
	"bun.lockb",
}

func resolveNodeImpactAdapter(root string, cfg config.Config) (adapter string, canonicalImpactScript bool, mismatch string) {
	info := config.DetectNodeRunner(root)
	switch cfg.Impact.Adapter {
	case "", "auto":
		if facts, err := config.InspectRoot(root); err == nil && len(facts.Projects) > 1 {
			return "", false, "mixed repository requires full suite"
		}
		if info.Ambiguous {
			return "", false, info.Note
		}
		if info.Runner == "vitest" || info.Runner == "jest" {
			return info.Runner, info.CanonicalImpactScript, ""
		}
		return "", false, ""
	case "vitest", "jest":
		if info.Ambiguous {
			return "", false, info.Note
		}
		if info.Runner != "" && info.Runner != cfg.Impact.Adapter {
			return "", false, fmt.Sprintf("configured adapter %q disagrees with detected runner %q", cfg.Impact.Adapter, info.Runner)
		}
		if !isRegularFile(root, "package.json") {
			return "", false, fmt.Sprintf("configured adapter %q requires package.json", cfg.Impact.Adapter)
		}
		return cfg.Impact.Adapter, info.CanonicalImpactScript, ""
	default:
		return "", false, fmt.Sprintf("adapter %q is not a Node impact adapter", cfg.Impact.Adapter)
	}
}

func resolveLocalNodeRunner(root, adapter string) ([]string, string, bool, string) {
	pkgDir := filepath.Join(root, "node_modules", adapter)
	pkgJSONPath := filepath.Join(pkgDir, "package.json")
	if info, err := os.Lstat(pkgJSONPath); err == nil && info.Mode().IsRegular() && info.Size() <= maxNodeManifestBytes {
		if body, err := os.ReadFile(pkgJSONPath); err == nil {
			var pkg struct {
				Version string          `json:"version"`
				Bin     json.RawMessage `json:"bin"`
			}
			if json.Unmarshal(body, &pkg) == nil {
				binRel := extractNodeBinEntry(pkg.Bin, adapter)
				if entry, ok := safePkgSubpath(pkgDir, binRel); ok {
					if nodeExe, err := exec.LookPath("node"); err == nil {
						return []string{nodeExe, entry}, pkg.Version, true, ""
					}
				}
			}
		}
	}
	candidates := []string{filepath.Join(root, "node_modules", ".bin", adapter)}
	if runtime.GOOS == "windows" {
		candidates = append([]string{filepath.Join(root, "node_modules", ".bin", adapter+".cmd")}, candidates...)
	}
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && info.Mode().IsRegular() {
			version := ""
			if raw, err := os.ReadFile(cand); err == nil {
				sum := sha256.Sum256(raw)
				version = "bin:" + hex.EncodeToString(sum[:8])
			}
			return []string{cand}, version, true, ""
		}
	}
	return nil, "", false, fmt.Sprintf("local %s runner not found in node_modules (network npx disabled)", adapter)
}

func resolveLocalVitestNodeEntry(root string) (nodeExe, entryPath, version string, ok bool, reason string) {
	pkgDir := filepath.Join(root, "node_modules", "vitest")
	pkgJSONPath := filepath.Join(pkgDir, "package.json")
	info, err := os.Lstat(pkgJSONPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxNodeManifestBytes {
		return "", "", "", false, "local vitest/node package manifest not found"
	}
	body, err := os.ReadFile(pkgJSONPath)
	if err != nil {
		return "", "", "", false, "cannot read local vitest package.json"
	}
	var pkg struct {
		Version string                     `json:"version"`
		Exports map[string]json.RawMessage `json:"exports"`
	}
	if json.Unmarshal(body, &pkg) != nil {
		return "", "", "", false, "cannot parse local vitest package.json"
	}
	rawExport, exists := pkg.Exports["./node"]
	if !exists {
		return "", "", "", false, "local vitest does not export ./node API"
	}
	relEntry := extractExportTarget(rawExport)
	entry, subOK := safePkgSubpath(pkgDir, relEntry)
	if !subOK {
		return "", "", "", false, "local vitest ./node entry could not be resolved"
	}
	exe, err := exec.LookPath("node")
	if err != nil {
		return "", "", "", false, "node executable not found on PATH"
	}
	return exe, entry, pkg.Version, true, ""
}

func extractExportTarget(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return strings.TrimSpace(single)
	}
	var mapping map[string]json.RawMessage
	if json.Unmarshal(raw, &mapping) != nil {
		return ""
	}
	for _, key := range []string{"import", "default"} {
		if sub, ok := mapping[key]; ok {
			if resolved := extractExportTarget(sub); resolved != "" {
				return resolved
			}
		}
	}
	return ""
}

func safePkgSubpath(pkgDir, rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", false
	}
	absPkgDir, err := filepath.Abs(pkgDir)
	if err != nil {
		return "", false
	}
	entry := filepath.Clean(filepath.Join(absPkgDir, filepath.FromSlash(rel)))
	check, err := filepath.Rel(absPkgDir, entry)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(os.PathSeparator)) {
		return "", false
	}
	info, err := os.Stat(entry)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return entry, true
}

func extractNodeBinEntry(raw json.RawMessage, adapter string) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return strings.TrimSpace(single)
	}
	var mapping map[string]string
	if json.Unmarshal(raw, &mapping) == nil {
		return strings.TrimSpace(mapping[adapter])
	}
	return ""
}

func probeNodeVersion(ctx context.Context, root string, deadline time.Time) (string, bool) {
	nodeExe, err := exec.LookPath("node")
	if err != nil {
		return "", false
	}
	timeout := nodeVersionTimeout
	if !deadline.IsZero() {
		rem := time.Until(deadline)
		if rem <= 0 {
			return "", false
		}
		if rem < timeout {
			timeout = rem
		}
	}
	proc, err := process.Run(ctx, process.Request{
		Argv: []string{nodeExe, "--version"}, Dir: root, Env: os.Environ(), Timeout: timeout,
	})
	if err != nil || proc.Outcome != process.OutcomeCompleted || proc.ExitCode != 0 || proc.CleanupError != nil {
		return "", false
	}
	ver := strings.TrimSpace(proc.Stdout)
	return ver, ver != ""
}

func nodeImpactFingerprintWithBlobs(ctx context.Context, root string, blobs map[string]string, adapter, runnerVersion string, cfg config.Config, command []string, deadline time.Time) (string, reuse.FingerprintParts, bool) {
	if blobs == nil {
		return "", reuse.FingerprintParts{}, false
	}
	nodeVer, ok := probeNodeVersion(ctx, root, deadline)
	if !ok {
		return "", reuse.FingerprintParts{}, false
	}
	tools := reuse.NodeToolInputs{
		Adapter:       adapter,
		NodeVersion:   nodeVer,
		RunnerVersion: runnerVersion,
		PackageJSON:   blobs["package.json"],
		ConfigBlobs:   make(map[string]string),
	}
	lockSet := make(map[string]bool, len(nodeLockfiles))
	for _, lf := range nodeLockfiles {
		lockSet[lf] = true
		if h, exists := blobs[lf]; exists && tools.LockfileName == "" {
			tools.LockfileName = lf
			tools.LockfileHash = h
		}
	}
	compiled := make([]*regexp.Regexp, 0, len(testplan.NodeSharedPaths))
	for _, pat := range testplan.NodeSharedPaths {
		if re, err := regexp.Compile("^" + gate.GlobToRegex(pat) + "$"); err == nil {
			compiled = append(compiled, re)
		}
	}
	for path, h := range blobs {
		if path == "package.json" || lockSet[path] {
			continue
		}
		for _, re := range compiled {
			if re.MatchString(path) {
				tools.ConfigBlobs[path] = h
				break
			}
		}
	}
	fp, parts := reuse.NodeFingerprintWithOptions(command, tools, os.Environ(), envPolicyOptions(cfg))
	return fp, parts, fp != ""
}

func nodeImpactFingerprint(ctx context.Context, root, initialTree, adapter, runnerVersion string, cfg config.Config, command []string, deadline time.Time) (string, reuse.FingerprintParts, bool) {
	blobs, ok := git.TreeBlobHashes(root, initialTree)
	if !ok {
		return "", reuse.FingerprintParts{}, false
	}
	return nodeImpactFingerprintWithBlobs(ctx, root, blobs, adapter, runnerVersion, cfg, command, deadline)
}
