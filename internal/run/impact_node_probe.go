package run

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
)

const (
	maxNodeArgvBytes      = 16 * 1024
	maxNodeReportBytes    = 8 * 1024 * 1024
	nodeProbeTimeout      = 30 * time.Second
	nodeReportTempPattern = "dfs-impact-report-*.json"
	vitestListTempPattern = "dfs-vitest-list-*.json"
	vitestNodeProbeScript = `
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
process.env.TEST ??= 'true';
process.env.VITEST ??= 'true';
process.env.NODE_ENV ??= 'test';
const mod = await import(pathToFileURL(process.env.DFS_VITEST_NODE_ENTRY).href);
if (typeof mod.createVitest !== 'function') throw new Error('vitest/node createVitest missing');
const changed = JSON.parse(process.env.DFS_VITEST_CHANGED_JSON || '[]');
const opts = { watch: false, run: true };
if (Array.isArray(changed) && changed.length > 0) {
  opts.related = changed.map((f) => path.resolve(process.cwd(), f));
}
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

func withEnvOverrides(base []string, overrides map[string]string) []string {
	keys := make(map[string]bool, len(overrides))
	for k := range overrides {
		if runtime.GOOS == "windows" {
			keys[strings.ToUpper(k)] = true
		} else {
			keys[k] = true
		}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		name, _, found := strings.Cut(entry, "=")
		lookup := name
		if runtime.GOOS == "windows" {
			lookup = strings.ToUpper(name)
		}
		if found && keys[lookup] {
			continue
		}
		out = append(out, entry)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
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
		target := filepath.Clean(cleaned)
		if evalTarget, err := filepath.EvalSymlinks(target); err == nil {
			target = filepath.Clean(evalTarget)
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

func runVitestNodeListProbe(ctx context.Context, root, tempDir, nodeExe, vitestNodeEntry string, changedFiles, baseEnv []string, deadline time.Time) ([]string, bool, string, bool) {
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
	tmpFile, err := os.CreateTemp(tempDir, vitestListTempPattern)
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
	env := withEnvOverrides(baseEnv, map[string]string{
		"DFS_VITEST_NODE_ENTRY":   vitestNodeEntry,
		"DFS_VITEST_CHANGED_JSON": string(changedJSON),
		"DFS_VITEST_LIST_OUT":     listOutPath,
	})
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

func runNodeListProbe(ctx context.Context, root, tempDir string, runner []string, adapter string, changedFiles, baseEnv []string, deadline time.Time) ([]string, bool, string, bool) {
	if ctx.Err() != nil {
		return nil, false, "canceled", true
	}
	if adapter == "vitest" {
		nodeExe, vitestNodeEntry, _, ok, reason := resolveLocalVitestNodeEntry(root)
		if !ok {
			return nil, false, reason, false
		}
		return runVitestNodeListProbe(ctx, root, tempDir, nodeExe, vitestNodeEntry, changedFiles, baseEnv, deadline)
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
		Argv: argv, Dir: root, Env: engine.SpawnEnv(root, argv, baseEnv), Timeout: timeout,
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
