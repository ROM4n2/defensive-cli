package run

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/internal/config"
	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/process"
	"github.com/ROM4n2/defensive-cli/internal/storage"
	"github.com/ROM4n2/defensive-cli/internal/testplan"
)

const impactProbeTimeout = 15 * time.Second
const impactProbeLimit = 8 * 1024 * 1024

// InspectImpact computes current-only candidates. It intentionally cannot
// authorize a reduced run: the verified old graph and runtime identity have
// not been persisted. Runtime file access and cross-process tests remain opaque.
func InspectImpact(options Options) InspectResult {
	result := InspectResult{Lines: []string{"Go impact plan: FULL (advisory only; no tests or receipt)."}, Action: "use the full test entry; candidates are research evidence, not coverage."}
	root := resolveRoot(options.ExplicitCwd)
	if root == "" {
		result.Reason = "inspect requires a Git worktree"
		result.ExitCode = 1
		return result
	}
	dir, ok := git.Dir(root)
	if !ok || !git.IsInsideWorkTree(root) {
		result.Reason = "inspect requires a Git worktree"
		result.ExitCode = 1
		return result
	}
	baseline := storage.Load(storage.StatePath(dir))
	if _, err := time.Parse(time.RFC3339, baseline.VerifiedAt); err != nil || baseline.Target != "all" || baseline.TreeHash == "" || baseline.FailCount != 0 {
		return impactNote(result, "no trusted full receipt tree; graph probe skipped")
	}
	changes, ok := git.ImpactChangedPaths(root, baseline.TreeHash)
	if !ok {
		return impactNote(result, "baseline diff has unknown/add/delete/rename inputs; graph probe skipped")
	}
	if len(changes) == 0 {
		return impactNote(result, "no tracked changes visible from receipt; full remains required")
	}
	for _, path := range changes {
		if !strings.HasSuffix(path, ".go") {
			return impactNote(result, "shared configuration or non-Go resource changed; graph probe skipped")
		}
	}
	if strings.TrimSpace(os.Getenv("GOFLAGS")) != "" {
		return impactNote(result, "custom GOFLAGS requires manual review; graph probe skipped")
	}
	facts, err := config.InspectRoot(root)
	if err != nil || len(facts.Projects) != 1 || facts.Projects[0].Engine != "Go" {
		return impactNote(result, "mixed or unknown project; graph probe skipped")
	}
	nested, nestedErr := testplan.Discover(root)
	if nestedErr != nil || len(nested) != 0 {
		return impactNote(result, "mixed, unknown or nested project; graph probe skipped")
	}
	packages, reason := probeImpactPackages(root)
	if reason != "" {
		return impactNote(result, reason)
	}
	candidates, ok := testplan.GoImpactCandidates(root, packages, changes)
	if !ok {
		return impactNote(result, "unknown file/build variant or incomplete package graph")
	}
	result.Lines = append(result.Lines, fmt.Sprintf("Current reverse-import candidates: %d (from %d changed files).", len(candidates), len(changes)))
	for i, name := range candidates {
		if i == 20 {
			result.Lines = append(result.Lines, fmt.Sprintf("... %d more candidates", len(candidates)-i))
			break
		}
		if len(name) <= 128 {
			result.Lines = append(result.Lines, fmt.Sprintf("  %q", name))
		} else {
			result.Lines = append(result.Lines, "  (long package name omitted)")
		}
	}
	return impactNote(result, "verified previous graph/toolchain identity unavailable; runtime dependencies and cross-process E2E are not represented")
}

func impactNote(result InspectResult, reason string) InspectResult {
	result.Lines = append(result.Lines, "Fallback: "+reason+".")
	return result
}

func probeImpactPackages(root string) ([]testplan.GoImpactPackage, string) {
	packages, reason, _ := probeImpactPackagesCtx(context.Background(), root)
	return packages, reason
}

func probeImpactPackagesCtx(ctx context.Context, root string) ([]testplan.GoImpactPackage, string, bool) {
	return probeImpactPackagesForModulesCtx(ctx, root, []string{""})
}

func moduleLabelsFromInvocations(invocations []invocation) []string {
	if len(invocations) == 0 {
		return []string{""}
	}
	seen := make(map[string]bool, len(invocations))
	labels := make([]string, 0, len(invocations))
	for _, inv := range invocations {
		if seen[inv.Label] {
			continue
		}
		seen[inv.Label] = true
		labels = append(labels, inv.Label)
	}
	return labels
}

func rewriteScratchLocalReplaces(ctx context.Context, resolvedRoot, modDir, scratchGoMod string, env []string) (string, bool) {
	end := time.Now().Add(impactProbeTimeout)
	module, ok := runJSONProbe("go", []string{"mod", "edit", "-json"}, modDir, end)
	if !ok || len(module) == 0 {
		return "cannot inspect go.mod replace directives", false
	}
	raw, exists := module["Replace"]
	if !exists || raw == nil {
		return "", true
	}
	replacements, ok := raw.([]any)
	if !ok {
		return "malformed go.mod replace metadata", false
	}
	var editArgs []string
	for _, item := range replacements {
		entry, ok := item.(map[string]any)
		if !ok {
			return "malformed go.mod replace entry", false
		}
		newMap, ok := entry["New"].(map[string]any)
		if !ok {
			return "malformed go.mod replace target", false
		}
		versionRaw, hasVersion := newMap["Version"]
		local := !hasVersion || versionRaw == nil
		if hasVersion {
			if s, ok := versionRaw.(string); ok {
				local = s == ""
			} else {
				local = false
			}
		}
		if !local {
			continue
		}
		pathRaw, ok := newMap["Path"].(string)
		if !ok || strings.TrimSpace(pathRaw) == "" {
			return "malformed local replace path", false
		}
		oldMap, ok := entry["Old"].(map[string]any)
		if !ok {
			return "malformed go.mod replace source", false
		}
		oldPath, ok := oldMap["Path"].(string)
		if !ok || strings.TrimSpace(oldPath) == "" {
			return "malformed go.mod replace source path", false
		}
		oldSpec := oldPath
		if oldVer, ok := oldMap["Version"].(string); ok && oldVer != "" {
			oldSpec = oldPath + "@" + oldVer
		}
		candidate := pathRaw
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(modDir, filepath.FromSlash(pathRaw))
		}
		manifest := filepath.Join(candidate, "go.mod")
		info, err := os.Lstat(manifest)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "local replace target has no readable regular go.mod", false
		}
		resolvedTarget, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return "local replace target could not be resolved", false
		}
		resolvedTarget, err = filepath.Abs(resolvedTarget)
		if err != nil {
			return "local replace target path invalid", false
		}
		rel, err := filepath.Rel(resolvedRoot, resolvedTarget)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "external local replace outside repository requires full suite", false
		}
		editArgs = append(editArgs, "-replace="+oldSpec+"="+resolvedTarget)
	}
	if len(editArgs) == 0 {
		return "", true
	}
	argv := append([]string{"go", "mod", "edit", "-modfile=" + scratchGoMod}, editArgs...)
	proc, err := process.Run(ctx, process.Request{
		Argv: argv, Dir: modDir, Env: env, Timeout: impactProbeTimeout, MaxCaptureBytes: impactProbeLimit,
	})
	if err != nil || proc.Outcome != process.OutcomeCompleted || proc.ExitCode != 0 {
		return "cannot prepare scratch module for local replace", false
	}
	return "", true
}

func probeImpactPackagesForModulesCtx(ctx context.Context, root string, moduleLabels []string) ([]testplan.GoImpactPackage, string, bool) {
	if ctx != nil && ctx.Err() != nil {
		return nil, "canceled before Go list probe", true
	}
	if len(moduleLabels) == 0 {
		moduleLabels = []string{""}
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		resolvedRoot = root
	}
	if abs, absErr := filepath.Abs(resolvedRoot); absErr == nil {
		resolvedRoot = abs
	}
	fields := "Dir,ImportPath,Name,ForTest,Module,Imports,TestImports,XTestImports,Deps,GoFiles,CgoFiles,TestGoFiles,XTestGoFiles,EmbedFiles,TestEmbedFiles,XTestEmbedFiles,IgnoredGoFiles,InvalidGoFiles,Error,DepsErrors"
	overrides := map[string]string{
		"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOSUMDB": "off", "GOVCS": "*:off", "GONOPROXY": "none",
		"GOENV": "off", "GOWORK": "off", "GOFLAGS": "",
	}
	if cgo := strings.TrimSpace(os.Getenv("CGO_ENABLED")); cgo != "" {
		overrides["CGO_ENABLED"] = cgo
	}
	env := overrideEnv(os.Environ(), overrides)
	if ctx == nil {
		ctx = context.Background()
	}

	packages := []testplan.GoImpactPackage{}
	for _, label := range moduleLabels {
		modDir := root
		if label != "" {
			modDir = filepath.Join(root, filepath.FromSlash(label))
		}
		tmp, err := os.MkdirTemp("", "dfs-go-impact-")
		if err != nil {
			return nil, "cannot create scratch module", false
		}
		needsReplace, ok := config.PrepareGoImpactModuleForDir(root, modDir, tmp)
		if !ok {
			_ = os.RemoveAll(tmp)
			return nil, "unsupported module/configuration; graph probe skipped", false
		}
		scratchGoMod := filepath.Join(tmp, "go.mod")
		if needsReplace {
			if reason, repOK := rewriteScratchLocalReplaces(ctx, resolvedRoot, modDir, scratchGoMod, env); !repOK {
				_ = os.RemoveAll(tmp)
				return nil, reason, ctx.Err() != nil
			}
		}
		proc, err := process.Run(ctx, process.Request{
			Argv: []string{"go", "list", "-deps", "-test", "-json=" + fields, "-mod=readonly", "-modfile=" + scratchGoMod, "./..."},
			Dir:  modDir, Env: env, Timeout: impactProbeTimeout, MaxCaptureBytes: impactProbeLimit,
		})
		_ = os.RemoveAll(tmp)
		if err != nil {
			return nil, "Go tool unavailable or could not start", ctx.Err() != nil
		}
		if proc.Outcome == process.OutcomeCanceled {
			return nil, "Go list canceled", true
		}
		if proc.CaptureTruncated {
			return nil, "Go list exceeded bounded output", false
		}
		if proc.Outcome != process.OutcomeCompleted || proc.CleanupError != nil {
			return nil, "Go list timed out or did not cleanly stop", false
		}
		if proc.ExitCode != 0 {
			return nil, "offline Go list failed (dependency/toolchain unavailable or invalid project)", false
		}
		decoder := json.NewDecoder(strings.NewReader(proc.Stdout))
		for {
			var pkg testplan.GoImpactPackage
			err := decoder.Decode(&pkg)
			if err == io.EOF {
				break
			}
			if err != nil || pkg.ImportPath == "" || len(packages) >= 20000 {
				return nil, "Go list graph incomplete or exceeds package limit", false
			}
			pkg.ModuleDir = label
			packages = append(packages, pkg)
		}
	}
	return packages, "", false
}
