package run

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

const impactProbeTimeout = 15 * time.Second
const impactProbeLimit = 8 * 1024 * 1024

func goModuleInvocations(root string, argv []string) []invocation {
	modules := testplan.GoModuleDirs(root)
	resolvedRoot := git.ResolveAbs(root)
	if len(modules) == 0 || (len(modules) == 1 && git.ResolveAbs(modules[0]) == resolvedRoot) {
		return []invocation{{Argv: argv}}
	}
	invocations := make([]invocation, 0, len(modules))
	for _, module := range modules {
		label := ""
		if rel, relErr := filepath.Rel(resolvedRoot, module); relErr == nil && rel != "." {
			label = filepath.ToSlash(rel)
		}
		invocations = append(invocations, invocation{
			Argv:  testplan.WithGoDir(argv, module, resolvedRoot),
			Label: label,
		})
	}
	return invocations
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

const maxImpactProbePackages = 20000

func probeImpactPackagesForModulesCtx(ctx context.Context, root string, moduleLabels []string) ([]testplan.GoImpactPackage, string, bool) {
	if ctx != nil && ctx.Err() != nil {
		return nil, "canceled before Go list probe", true
	}
	if len(moduleLabels) == 0 {
		moduleLabels = []string{""}
	}
	goWorkMode, customReason := config.GoWorkEnvState(root)
	if goWorkMode == config.GoWorkModeCustom {
		return nil, customReason, false
	}
	if goWorkMode != config.GoWorkModeOff && config.HasValidGoWork(root) {
		return probeImpactPackagesForGoWorkCtx(ctx, root, moduleLabels, "./...")
	}
	packages := []testplan.GoImpactPackage{}
	for _, label := range moduleLabels {
		modPkgs, reason, canceled := probeImpactPackagesForPatternCtx(ctx, root, label, "./...")
		if canceled || reason != "" {
			return nil, reason, canceled
		}
		if len(packages)+len(modPkgs) > maxImpactProbePackages {
			return nil, "Go list graph incomplete or exceeds package limit", false
		}
		packages = append(packages, modPkgs...)
	}
	return packages, "", false
}

// probeImpactPackagesForPatternCtx runs offline `go list -deps -test -json` for
// one module and package pattern (e.g., "./..." or "./internal/reuse") using an
// isolated scratch go.mod or go.work so repository files remain untouched.
func probeImpactPackagesForPatternCtx(ctx context.Context, root, moduleLabel, pattern string) ([]testplan.GoImpactPackage, string, bool) {
	if ctx != nil && ctx.Err() != nil {
		return nil, "canceled before Go list probe", true
	}
	if strings.TrimSpace(pattern) == "" {
		pattern = "./..."
	}
	goWorkMode, customReason := config.GoWorkEnvState(root)
	if goWorkMode == config.GoWorkModeCustom {
		return nil, customReason, false
	}
	if goWorkMode != config.GoWorkModeOff && config.HasValidGoWork(root) {
		return probeImpactPackagesForGoWorkCtx(ctx, root, []string{moduleLabel}, pattern)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		resolvedRoot = root
	}
	if abs, absErr := filepath.Abs(resolvedRoot); absErr == nil {
		resolvedRoot = abs
	}
	fields := goImpactListFields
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

	modDir := root
	if moduleLabel != "" {
		modDir = filepath.Join(root, filepath.FromSlash(moduleLabel))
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
		Argv: []string{"go", "list", "-deps", "-test", "-json=" + fields, "-mod=readonly", "-modfile=" + scratchGoMod, pattern},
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
	packages := []testplan.GoImpactPackage{}
	decoder := json.NewDecoder(strings.NewReader(proc.Stdout))
	for {
		var pkg testplan.GoImpactPackage
		err := decoder.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil || pkg.ImportPath == "" || len(packages) >= maxImpactProbePackages {
			return nil, "Go list graph incomplete or exceeds package limit", false
		}
		pkg.ModuleDir = moduleLabel
		packages = append(packages, pkg)
	}
	return packages, "", false
}
