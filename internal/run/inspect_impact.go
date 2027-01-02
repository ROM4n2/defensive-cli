package run

import (
	"context"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func shortImpactHash(value string) string {
	if len(value) >= 10 {
		return value[:10]
	}
	return value
}

func displayModuleDir(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return "."
	}
	return dir
}

func displayModuleLabels(labels []string) []string {
	out := make([]string, 0, len(labels))
	for _, label := range labels {
		out = append(out, displayModuleDir(label))
	}
	return out
}

func isImpactAbsolutePath(value string) bool {
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, `\`) || strings.HasPrefix(strings.ToLower(value), "file:") {
		return true
	}
	return len(value) >= 3 &&
		((value[0] >= 'A' && value[0] <= 'Z') || (value[0] >= 'a' && value[0] <= 'z')) &&
		value[1] == ':' && (value[2] == '/' || value[2] == '\\')
}

func sanitizeImpactText(value string) string {
	if isImpactAbsolutePath(value) {
		return "<absolute-path>"
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
}

func countTestableGoNodes(snap testplan.GoGraphSnapshot) int {
	total := 0
	for _, node := range snap.Nodes {
		if node.HasTests {
			total++
		}
	}
	return total
}

func candidateModuleDirs(packages []testplan.GoImpactPackage) map[string]string {
	dirs := make(map[string]string)
	for _, pkg := range packages {
		if pkg.Module == nil || !pkg.Module.Main {
			continue
		}
		name := strings.SplitN(pkg.ImportPath, " [", 2)[0]
		if pkg.ForTest != "" && (name == pkg.ForTest || name == pkg.ForTest+"_test") {
			name = pkg.ForTest
		}
		if name == "" || (pkg.ForTest == "" && pkg.Name == "main" && strings.HasSuffix(name, ".test")) {
			continue
		}
		if _, exists := dirs[name]; !exists {
			dirs[name] = displayModuleDir(pkg.ModuleDir)
		}
	}
	return dirs
}

func evaluateImpactInspect(options Options) (inspectImpactJSONPayload, InspectResult, bool) {
	repo := git.ResolveRepoContext(options.ExplicitCwd)
	if !repo.InRepo || !repo.InWorkTree || repo.Root == "" || repo.GitDir == "" {
		return inspectImpactJSONPayload{}, InspectResult{
			Reason:   "inspect --impact requires a Git worktree",
			Action:   "run `dfs-cli inspect --impact` from inside a Git repository.",
			ExitCode: 1,
		}, false
	}
	root := repo.Root
	gitDir := repo.GitDir

	cfg, err := config.Load(root)
	if err != nil {
		return inspectImpactJSONPayload{}, InspectResult{
			Reason:   "inspect --impact: cannot load .dfs.toml (details omitted).",
			Action:   "fix .dfs.toml (run `dfs-cli inspect --schema` for valid keys), then re-run `dfs-cli inspect --impact`.",
			ExitCode: 1,
		}, false
	}

	report := inspectImpactJSONPayload{
		SchemaVersion:   InspectJSONSchemaVersion,
		ReadOnly:        true,
		Advisory:        true,
		Adapter:         "unknown",
		Mode:            "unknown",
		Decision:        "fallback",
		BaselineSource:  "none",
		Modules:         []string{},
		MatchedTriggers: []string{},
		Units:           []inspectImpactUnitJSON{},
		ChangedEnvKeys:  []string{},
	}

	engineName := engine.For(cfg.TestCommand)
	admission := testplan.EvaluateAutoAdmission(buildAdmissionInput(root, cfg, engineName, false, Options{}))
	switch {
	case cfg.Impact.Mode == "off" || (cfg.Impact.EnabledSet && !cfg.Impact.Enabled):
		report.Mode = "off"
	case cfg.Impact.IsReviewed():
		report.Mode = "reviewed"
	case admission.AutoMode:
		report.Mode = "auto"
	default:
		report.Mode = "full_only"
	}

	baselinePath := storage.ImpactBaselinePath(gitDir)
	baseline, hasBaseline := storage.LoadImpactBaseline(baselinePath)
	corruptBaseline := !hasBaseline && isExistingRegularFile(baselinePath)

	switch cfg.Impact.Adapter {
	case "pytest":
		return evaluatePythonImpactInspect(root, gitDir, cfg, report, baseline, hasBaseline, corruptBaseline), InspectResult{}, true
	case "vitest", "jest":
		return evaluateNodeImpactInspect(root, gitDir, cfg.Impact.Adapter, cfg, report, baseline, hasBaseline, corruptBaseline), InspectResult{}, true
	}
	if hasBaseline && cfg.Impact.Adapter != "go" {
		switch baseline.Adapter {
		case "pytest":
			return evaluatePythonImpactInspect(root, gitDir, cfg, report, baseline, hasBaseline, corruptBaseline), InspectResult{}, true
		case "vitest", "jest":
			return evaluateNodeImpactInspect(root, gitDir, baseline.Adapter, cfg, report, baseline, hasBaseline, corruptBaseline), InspectResult{}, true
		}
	}
	if admission.Verdict == testplan.AdmissionBlockMixedOrNested {
		report.FallbackReason = "mixed, unknown or nested project; graph probe skipped"
		return report, InspectResult{}, true
	}
	if cfg.Impact.Adapter == "" || cfg.Impact.Adapter == "auto" {
		if facts, err := config.InspectRoot(root); err == nil && len(facts.Projects) > 1 {
			report.FallbackReason = "mixed repository requires full suite"
			return report, InspectResult{}, true
		}
		if engineName == "pytest" {
			return evaluatePythonImpactInspect(root, gitDir, cfg, report, baseline, hasBaseline, corruptBaseline), InspectResult{}, true
		}
		if engineName != "go" {
			info := config.DetectNodeRunner(root)
			if info.Runner == "vitest" || info.Runner == "jest" {
				return evaluateNodeImpactInspect(root, gitDir, info.Runner, cfg, report, baseline, hasBaseline, corruptBaseline), InspectResult{}, true
			}
			report.FallbackReason = "mixed or unknown project; graph probe skipped"
			return report, InspectResult{}, true
		}
	}
	if !hasGoProjectRoot(root) || !engine.IsGoTest(cfg.TestCommand) {
		report.FallbackReason = "mixed or unknown project; graph probe skipped"
		return report, InspectResult{}, true
	}

	report.Adapter = "go"
	invocations, skippedModules, modFail := goModuleInvocationsWithOptions(root, cfg.TestCommand, cfg, options)
	if modFail != nil {
		return inspectImpactJSONPayload{}, InspectResult{
			ExitCode: 1,
			Reason:   modFail.Reason,
			Action:   modFail.Action,
		}, false
	}
	moduleLabels := moduleLabelsFromInvocations(invocations)
	report.Modules = displayModuleLabels(moduleLabels)
	if len(skippedModules) > 0 {
		report.SkippedModules = make([]inspectSkippedModuleJSON, len(skippedModules))
		for i, mod := range skippedModules {
			report.SkippedModules[i] = inspectSkippedModuleJSON{
				Path:   sanitizeImpactText(mod.Path),
				Reason: sanitizeImpactText(mod.Reason),
			}
		}
	}

	if report.Mode == "off" {
		report.FallbackReason = "impact selection disabled by configuration (tests.impact mode=off)"
		return report, InspectResult{}, true
	}
	if corruptBaseline {
		report.FallbackReason = "impact baseline unreadable or schema mismatch; run bare `dfs-cli run` to rebuild"
		return report, InspectResult{}, true
	}

	if hasBaseline {
		report.BaselineSource = "impact_baseline"
		report.BaselineTree = shortImpactHash(baseline.Tree)
		if report.Mode == "full_only" {
			report.FallbackReason = "impact selection inactive under current [tests] configuration (fast_command/resume/reuse_full/scopes takes precedence)"
			return report, InspectResult{}, true
		}
		if !reuse.FullGoCommand(cfg.TestCommand) {
			report.FallbackReason = "custom go test flags require full run"
			return report, InspectResult{}, true
		}
		freshInvocations := uncachedImpactInvocations(invocations)
		fingerprint, fpParts, fpOK := impactFingerprint(root, cfg, freshInvocations, time.Now().Add(impactProbeTimeout))
		if !fpOK {
			report.FallbackReason = "cannot probe Go toolchain inputs"
			return report, InspectResult{}, true
		}
		diffRes, diffOK := git.DiffWorktreeFromTreeReadOnly(root, baseline.Tree, true)
		if !diffOK {
			report.FallbackReason = "cannot diff impact baseline tree against worktree"
			return report, InspectResult{}, true
		}
		report.CurrentTree = shortImpactHash(diffRes.CurrentTree)
		report.ChangedFilesCount = len(diffRes.Changes)
		oldSnap := baselineToSnapshot(baseline)
		report.TotalTestable = countTestableGoNodes(oldSnap)
		if reuse.DisabledByCI(os.Environ()) {
			report.FallbackReason = "CI environment disables impact selection"
			return report, InspectResult{}, true
		}
		cacheState := loadUnitCacheStateSilent(gitDir)
		if len(cacheState.LastFailedUnits) == 0 && len(cfg.Impact.AlwaysRun) == 0 {
			if _, hit := reuse.LookupFullPass(cacheState, diffRes.CurrentTree, fingerprint); hit {
				report.Decision = "reuse_full"
				return report, InspectResult{}, true
			}
		}
		if baseline.Fingerprint != fingerprint {
			oldParts := storageToReuseFingerprintParts(baseline.FingerprintParts)
			report.FallbackReason = reuse.DescribeFingerprintChange(oldParts, fpParts, cfg.Cache.EnvKeysSet)
			applyChangedEnvDiagnostics(&report, oldParts, fpParts)
			return report, InspectResult{}, true
		}
		if len(diffRes.Changes) == 0 {
			report.FallbackReason = "no changed paths since baseline"
			return report, InspectResult{}, true
		}
		pkgs, probeReason, _ := probeImpactPackagesForModulesCtx(context.Background(), root, moduleLabels)
		if probeReason != "" {
			report.FallbackReason = probeReason
			return report, InspectResult{}, true
		}
		newSnap, snapReason, snapOK := testplan.BuildGoGraphSnapshot(root, pkgs)
		if !snapOK {
			report.FallbackReason = snapReason
			return report, InspectResult{}, true
		}
		report.TotalTestable = countTestableGoNodes(newSnap)
		changes := make([]testplan.TreeChange, len(diffRes.Changes))
		for i, c := range diffRes.Changes {
			changes[i] = testplan.TreeChange{Status: c.Status, Path: c.Path}
		}
		sel := testplan.SelectGoImpact(testplan.GoImpactInput{
			Changes:          changes,
			ChangeOK:         true,
			OldGraph:         &oldSnap,
			NewGraph:         &newSnap,
			SharedPaths:      append([]string(nil), cfg.Scopes.SharedPaths...),
			Triggers:         triggerRulesFromConfig(cfg.Impact.Triggers),
			AlwaysRun:        append([]string(nil), cfg.Impact.AlwaysRun...),
			LastFailedUnits:  append([]string(nil), cacheState.LastFailedUnits...),
			MaxAffectedRatio: cfg.Impact.MaxAffectedRatio,
			AutoMode:         report.Mode == "auto",
		})
		if sel.Fallback {
			report.FallbackReason = sel.FallbackReason
			return report, InspectResult{}, true
		}
		report.Decision = "impact"
		report.TotalTestable = sel.TotalTestable
		report.SelectedCount = len(sel.Units)
		if len(sel.MatchedTriggers) > 0 {
			report.MatchedTriggers = make([]string, len(sel.MatchedTriggers))
			for i, trig := range sel.MatchedTriggers {
				report.MatchedTriggers[i] = sanitizeImpactText(trig)
			}
		}
		for _, u := range sel.Units {
			action := "execute"
			if u.Cacheable {
				unitHash := impactUnitHash(u, diffRes.CurrentTree, newSnap, diffRes.Blobs)
				if _, hit := reuse.LookupUnitPass(cacheState, u.ID, baseline.Tree, fingerprint, unitHash, true); hit {
					action = "reuse"
				}
			}
			if action == "reuse" {
				report.ReuseCount++
			} else {
				report.RunCount++
			}
			report.Units = append(report.Units, inspectImpactUnitJSON{
				ID:        sanitizeImpactText(u.ID),
				ModuleDir: displayModuleDir(u.ModuleDir),
				Action:    action,
				Cacheable: u.Cacheable,
				Reason:    sanitizeImpactText(u.Reason),
			})
		}
		return report, InspectResult{}, true
	}

	// Legacy shadow compatibility path when no dfs-impact-baseline.json exists.
	rec := storage.Load(storage.StatePath(gitDir))
	if _, err := time.Parse(time.RFC3339, rec.VerifiedAt); err != nil || rec.Target != "all" || rec.TreeHash == "" || rec.FailCount != 0 {
		report.FallbackReason = "no trusted full receipt tree; graph probe skipped"
		return report, InspectResult{}, true
	}
	report.BaselineSource = "receipt_only"
	report.BaselineTree = shortImpactHash(rec.TreeHash)
	changes, ok := git.ImpactChangedPaths(root, rec.TreeHash)
	if !ok {
		report.FallbackReason = "baseline diff has unknown/add/delete/rename inputs; graph probe skipped"
		return report, InspectResult{}, true
	}
	report.ChangedFilesCount = len(changes)
	if len(changes) == 0 {
		report.FallbackReason = "no tracked changes visible from receipt; full remains required"
		return report, InspectResult{}, true
	}
	for _, path := range changes {
		if !strings.HasSuffix(path, ".go") {
			report.FallbackReason = "shared configuration or non-Go resource changed; graph probe skipped"
			return report, InspectResult{}, true
		}
	}
	if strings.TrimSpace(os.Getenv("GOFLAGS")) != "" {
		report.FallbackReason = "custom GOFLAGS requires manual review; graph probe skipped"
		return report, InspectResult{}, true
	}
	pkgs, reason, _ := probeImpactPackagesForModulesCtx(context.Background(), root, moduleLabels)
	if reason != "" {
		report.FallbackReason = reason
		return report, InspectResult{}, true
	}
	candidates, ok := testplan.GoImpactCandidates(root, pkgs, changes)
	if !ok {
		report.FallbackReason = "unknown file/build variant or incomplete package graph"
		return report, InspectResult{}, true
	}
	modDirs := candidateModuleDirs(pkgs)
	report.SelectedCount = len(candidates)
	for _, name := range candidates {
		modDir := modDirs[name]
		if modDir == "" {
			modDir = "."
		}
		report.Units = append(report.Units, inspectImpactUnitJSON{
			ID:        sanitizeImpactText(name),
			ModuleDir: modDir,
			Action:    "candidate",
			Cacheable: false,
			Reason:    "reverse-import candidate (shadow)",
		})
	}
	report.FallbackReason = "verified previous graph/toolchain identity unavailable; runtime dependencies and cross-process E2E are not represented"
	return report, InspectResult{}, true
}
