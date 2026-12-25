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
	"sort"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/internal/config"
	"github.com/ROM4n2/defensive-cli/internal/engine"
	"github.com/ROM4n2/defensive-cli/internal/gate"
	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/process"
	"github.com/ROM4n2/defensive-cli/internal/reuse"
	"github.com/ROM4n2/defensive-cli/internal/testplan"
)

const (
	maxNodeArgvBytes       = 16 * 1024
	maxNodeReportBytes     = 8 * 1024 * 1024
	maxNodeManifestBytes   = 256 * 1024
	nodeProbeTimeout       = 30 * time.Second
	nodeVersionTimeout     = 3 * time.Second
	nodeReportTempPattern  = "dfs-impact-report-*.json"
	vitestListTempPattern  = "dfs-vitest-list-*.json"
	vitestNodeProbeScript  = `
import fs from 'node:fs';
import { pathToFileURL } from 'node:url';
const mod = await import(pathToFileURL(process.env.DFS_VITEST_NODE_ENTRY).href);
if (typeof mod.createVitest !== 'function') throw new Error('vitest/node createVitest missing');
const changed = JSON.parse(process.env.DFS_VITEST_CHANGED_JSON || '[]');
const opts = { watch: false, run: true };
if (Array.isArray(changed) && changed.length > 0) opts.related = changed;
const ctx = await mod.createVitest('test', opts);
try {
  if (typeof ctx.getRelevantTestSpecifications !== 'function') throw new Error('getRelevantTestSpecifications missing');
  const specs = await ctx.getRelevantTestSpecifications();
  const out = specs.map((s) => ({ file: (s && (s.moduleId || s.file)) || String(s) }));
  fs.writeFileSync(process.env.DFS_VITEST_LIST_OUT, JSON.stringify(out), 'utf8');
} finally {
  if (typeof ctx.close === 'function') await ctx.close();
}
`
)

var nodeLockfiles = []string{
	"pnpm-lock.yaml",
	"package-lock.json",
	"npm-shrinkwrap.json",
	"yarn.lock",
	"bun.lock",
	"bun.lockb",
}

func resolveNodeImpactAdapter(root string, cfg config.Config) (adapter string, scriptMatched bool, mismatch string) {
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
			return info.Runner, info.ScriptMatched, ""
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
		return cfg.Impact.Adapter, info.ScriptMatched, ""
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

func nodeImpactFingerprint(ctx context.Context, root, initialTree, adapter, runnerVersion string, cfg config.Config, command []string, deadline time.Time) (string, bool) {
	nodeVer, ok := probeNodeVersion(ctx, root, deadline)
	if !ok {
		return "", false
	}
	blobs, ok := git.TreeBlobHashes(root, initialTree)
	if !ok {
		return "", false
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
	fp := reuse.NodeFingerprintWithAllowlist(command, tools, os.Environ(), cfg.Cache.EnvKeys, cfg.Cache.EnvKeysSet)
	return fp, fp != ""
}

func argvByteLen(argv []string) int {
	total := 0
	for _, a := range argv {
		total += len(a) + 3
	}
	return total
}

func normalizeNodeReportPath(root, raw string) (string, bool) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", false
	}
	if filepath.IsAbs(cleaned) {
		absRoot, err := filepath.Abs(root)
		if err != nil {
			return "", false
		}
		if evalRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
			absRoot = evalRoot
		}
		target := cleaned
		if evalTarget, err := filepath.EvalSymlinks(target); err == nil {
			target = evalTarget
		}
		rel, err := filepath.Rel(absRoot, target)
		if err != nil {
			return "", false
		}
		if runtime.GOOS == "windows" && strings.HasPrefix(rel, "..") {
			if strings.HasPrefix(strings.ToLower(target), strings.ToLower(absRoot)+string(os.PathSeparator)) {
				rel = target[len(absRoot)+1:]
			}
		}
		cleaned = rel
	}
	cleaned = strings.ReplaceAll(cleaned, "\\", "/")
	for strings.HasPrefix(cleaned, "./") {
		cleaned = cleaned[2:]
	}
	if cleaned == "" || strings.HasPrefix(cleaned, "/") || (len(cleaned) >= 2 && cleaned[1] == ':') {
		return "", false
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == ".." {
			return "", false
		}
	}
	return cleaned, true
}

func parseNodeListOutput(root string, raw []byte) ([]string, bool) {
	var stringsOut []string
	var items []string
	if err := json.Unmarshal(raw, &stringsOut); err == nil {
		items = stringsOut
	} else {
		var objects []struct {
			File string `json:"file"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &objects); err != nil {
			return nil, false
		}
		items = make([]string, 0, len(objects))
		for _, obj := range objects {
			if strings.TrimSpace(obj.File) != "" {
				items = append(items, obj.File)
			} else if strings.TrimSpace(obj.Name) != "" {
				items = append(items, obj.Name)
			}
		}
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		norm, ok := normalizeNodeReportPath(root, item)
		if !ok {
			return nil, false
		}
		if !seen[norm] {
			seen[norm] = true
			out = append(out, norm)
		}
	}
	sort.Strings(out)
	return out, true
}

func runVitestNodeListProbe(ctx context.Context, root, gitDir, nodeExe, vitestNodeEntry string, changedFiles []string, deadline time.Time) ([]string, bool, string, bool) {
	if ctx.Err() != nil {
		return nil, false, "canceled", true
	}
	if changedFiles == nil {
		changedFiles = []string{}
	}
	changedJSON, err := json.Marshal(changedFiles)
	if err != nil {
		return nil, false, "cannot serialize changed files for vitest/node probe", false
	}
	if len(changedJSON) > maxNodeArgvBytes {
		return nil, false, "impact probe changed-file payload exceeds 16 KiB limit", false
	}
	tmpFile, err := os.CreateTemp(gitDir, vitestListTempPattern)
	if err != nil {
		return nil, false, "cannot create ephemeral vitest list file", false
	}
	listOutPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(listOutPath)

	timeout := nodeProbeTimeout
	if !deadline.IsZero() {
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, false, "impact probe deadline exceeded", false
		}
		if rem < timeout {
			timeout = rem
		}
	}
	env := append(os.Environ(),
		"DFS_VITEST_NODE_ENTRY="+vitestNodeEntry,
		"DFS_VITEST_CHANGED_JSON="+string(changedJSON),
		"DFS_VITEST_LIST_OUT="+listOutPath,
	)
	proc, err := process.Run(ctx, process.Request{
		Argv: []string{nodeExe, "--input-type=module", "-e", vitestNodeProbeScript},
		Dir:  root, Env: env, Timeout: timeout,
	})
	if err != nil {
		return nil, false, "cannot run vitest/node list probe: " + err.Error(), false
	}
	if proc.Outcome == process.OutcomeCanceled {
		return nil, false, "canceled", true
	}
	if proc.Outcome != process.OutcomeCompleted || proc.ExitCode != 0 || proc.CleanupError != nil {
		return nil, false, fmt.Sprintf("vitest/node list probe failed (exit %d)", proc.ExitCode), false
	}
	raw, ok := readBoundedReport(listOutPath)
	if !ok {
		return nil, false, "vitest/node list probe produced no readable JSON output", false
	}
	files, ok := parseNodeListOutput(root, raw)
	if !ok {
		return nil, false, "vitest/node list probe returned invalid JSON", false
	}
	return files, true, "", false
}

func runNodeListProbe(ctx context.Context, root, gitDir string, runner []string, adapter string, changedFiles []string, deadline time.Time) ([]string, bool, string, bool) {
	if ctx.Err() != nil {
		return nil, false, "canceled", true
	}
	if adapter == "vitest" {
		nodeExe, vitestNodeEntry, _, ok, reason := resolveLocalVitestNodeEntry(root)
		if !ok {
			return nil, false, reason, false
		}
		return runVitestNodeListProbe(ctx, root, gitDir, nodeExe, vitestNodeEntry, changedFiles, deadline)
	}
	argv := append([]string(nil), runner...)
	argv = append(argv, "--listTests", "--json")
	if len(changedFiles) > 0 {
		argv = append(argv, "--findRelatedTests")
		argv = append(argv, changedFiles...)
	}
	if argvByteLen(argv) > maxNodeArgvBytes {
		return nil, false, "impact probe command exceeds 16 KiB argv limit", false
	}
	timeout := nodeProbeTimeout
	if !deadline.IsZero() {
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, false, "impact probe deadline exceeded", false
		}
		if rem < timeout {
			timeout = rem
		}
	}
	proc, err := process.Run(ctx, process.Request{
		Argv: argv, Dir: root, Env: engine.SpawnEnv(root, argv, os.Environ()), Timeout: timeout,
	})
	if err != nil {
		return nil, false, "cannot run jest list probe: " + err.Error(), false
	}
	if proc.Outcome == process.OutcomeCanceled {
		return nil, false, "canceled", true
	}
	if proc.Outcome != process.OutcomeCompleted || proc.ExitCode != 0 || proc.CleanupError != nil {
		return nil, false, fmt.Sprintf("jest list probe failed (exit %d)", proc.ExitCode), false
	}
	files, ok := parseNodeListOutput(root, []byte(proc.Stdout))
	if !ok {
		return nil, false, "jest list probe returned invalid JSON", false
	}
	return files, true, "", false
}

func readBoundedReport(path string) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxNodeReportBytes {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil || int64(len(raw)) > maxNodeReportBytes {
		return nil, false
	}
	return raw, true
}

func mergeNormalizedNodeFiles(root string, rawFiles map[string]engine.NodeFileEvidence) map[string]engine.NodeFileEvidence {
	merged := make(map[string]engine.NodeFileEvidence, len(rawFiles))
	for file, f := range rawFiles {
		norm, ok := normalizeNodeReportPath(root, file)
		if !ok {
			continue
		}
		if prev, exists := merged[norm]; exists {
			merged[norm] = engine.NodeFileEvidence{
				File:   norm,
				Passed: prev.Passed + f.Passed,
				Failed: prev.Failed + f.Failed,
				OK:     prev.OK && f.OK,
			}
		} else {
			f.File = norm
			merged[norm] = f
		}
	}
	return merged
}

// failedNodeFilesFromReport records every selected file lacking confirmed
// passing evidence (including crashed or omitted files) so LastFailedUnits
// never drops an unverified test on partial JSON output.
func failedNodeFilesFromReport(root, reportPath string, toRunIDs []string) []string {
	raw, ok := readBoundedReport(reportPath)
	if !ok {
		return toRunIDs
	}
	ev, ok := engine.ParseNodeJSONReport(raw)
	if !ok {
		return toRunIDs
	}
	normFiles := mergeNormalizedNodeFiles(root, ev.Files)
	failedSet := make(map[string]bool)
	for _, id := range toRunIDs {
		f, exists := normFiles[id]
		if !exists || !f.OK || f.Failed > 0 || f.Passed <= 0 {
			failedSet[id] = true
		}
	}
	for norm, f := range normFiles {
		if !f.OK || f.Failed > 0 {
			failedSet[norm] = true
		}
	}
	if len(failedSet) == 0 {
		return toRunIDs
	}
	failed := make([]string, 0, len(failedSet))
	for id := range failedSet {
		failed = append(failed, id)
	}
	sort.Strings(failed)
	return failed
}

func hasVitestRegexMeta(path string) bool {
	return strings.ContainsAny(path, "[]()+*?{}^$")
}
