package run

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func inspectMultilangBaselinePrecheck(report *inspectImpactJSONPayload, adapter string, baseline storage.ImpactBaselineRecord, hasBaseline, corruptBaseline bool) bool {
	if report.Mode == "off" {
		report.FallbackReason = "impact selection disabled by configuration (tests.impact mode=off)"
		return false
	}
	if corruptBaseline {
		report.FallbackReason = "impact baseline unreadable or schema mismatch; run bare `dfs-cli run` to rebuild"
		return false
	}
	if !hasBaseline {
		report.FallbackReason = "no trusted full impact baseline; run bare `dfs-cli run` to establish one"
		return false
	}
	report.BaselineSource = "impact_baseline"
	report.BaselineTree = shortImpactHash(baseline.Tree)
	if baseline.Adapter != adapter {
		report.FallbackReason = "impact baseline adapter changed"
		return false
	}
	if report.Mode == "full_only" {
		report.FallbackReason = "impact selection inactive under current [tests] configuration (fast_command/resume/reuse_full/scopes takes precedence)"
		return false
	}
	return true
}

func evaluatePythonImpactInspect(root, gitDir string, cfg config.Config, report inspectImpactJSONPayload, baseline storage.ImpactBaselineRecord, hasBaseline, corruptBaseline bool) inspectImpactJSONPayload {
	report.Adapter = "pytest"
	report.Modules = []string{"."}
	if report.Mode == "off" {
		report.FallbackReason = "impact selection disabled by configuration (tests.impact mode=off)"
		return report
	}
	if corruptBaseline {
		report.FallbackReason = "impact baseline unreadable or schema mismatch; run bare `dfs-cli run` to rebuild"
		return report
	}
	if hasBaseline {
		report.BaselineSource = "impact_baseline"
		report.BaselineTree = shortImpactHash(baseline.Tree)
	}
	pyOK, mismatch := resolvePythonImpactAdapter(root, cfg)
	if mismatch != "" {
		report.FallbackReason = mismatch
		return report
	}
	if !pyOK {
		report.FallbackReason = "mixed or unknown project; graph probe skipped"
		return report
	}
	if !inspectMultilangBaselinePrecheck(&report, "pytest", baseline, hasBaseline, corruptBaseline) {
		return report
	}
	if eligible, reason := engine.PythonCommandAllowlisted(cfg.TestCommand); !eligible {
		report.FallbackReason = reason
		return report
	}
	diffRes, diffOK := git.DiffWorktreeFromTreeReadOnly(root, baseline.Tree, true)
	if !diffOK {
		report.FallbackReason = "cannot diff impact baseline tree against worktree"
		return report
	}
	report.CurrentTree = shortImpactHash(diffRes.CurrentTree)
	report.ChangedFilesCount = len(diffRes.Changes)
	oldSnap := baselineToPythonSnapshot(baseline)
	report.TotalTestable = oldSnap.TotalTestable
	if reuse.DisabledByCI(os.Environ()) {
		report.FallbackReason = "CI environment disables impact selection"
		return report
	}
	fingerprint, fpParts, fpOK := pythonImpactFingerprintWithBlobs(context.Background(), root, diffRes.Blobs, cfg, cfg.TestCommand, time.Now().Add(impactProbeTimeout))
	if !fpOK {
		report.FallbackReason = "cannot probe Python/pytest toolchain inputs"
		return report
	}
	cacheState := loadUnitCacheStateSilent(gitDir)
	if len(cacheState.LastFailedUnits) == 0 && len(cfg.Impact.AlwaysRun) == 0 {
		if _, hit := reuse.LookupFullPass(cacheState, diffRes.CurrentTree, fingerprint); hit {
			report.Decision = "reuse_full"
			return report
		}
	}
	if baseline.Fingerprint != fingerprint {
		oldParts := storageToReuseFingerprintParts(baseline.FingerprintParts)
		report.FallbackReason = reuse.DescribeFingerprintChange(oldParts, fpParts, cfg.Cache.EnvKeysSet)
		applyChangedEnvDiagnostics(&report, oldParts, fpParts)
		return report
	}
	if len(diffRes.Changes) == 0 {
		report.FallbackReason = "no changed paths since baseline"
		return report
	}
	sources, readErr, readOK := readPythonSources(root, diffRes.Blobs)
	if !readOK {
		report.FallbackReason = readErr
		return report
	}
	newSnap, snapErr, snapOK := testplan.BuildPythonGraphSnapshot(sources)
	if !snapOK {
		report.FallbackReason = snapErr
		return report
	}
	report.TotalTestable = newSnap.TotalTestable
	changes := make([]testplan.TreeChange, len(diffRes.Changes))
	for i, c := range diffRes.Changes {
		changes[i] = testplan.TreeChange{Status: c.Status, Path: c.Path}
	}
	sel := testplan.SelectPythonImpact(testplan.PythonImpactInput{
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
		return report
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
			unitHash := pythonUnitHash(u, cfg.TestCommand, diffRes.CurrentTree, newSnap, diffRes.Blobs)
			if _, hit := reuse.LookupUnitPass(cacheState, u.ID, baseline.Tree, fingerprint, unitHash, u.Cacheable); hit {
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
			ModuleDir: ".",
			Action:    action,
			Cacheable: u.Cacheable,
			Reason:    sanitizeImpactText(u.Reason),
		})
	}
	return report
}

func evaluateNodeImpactInspect(root, gitDir, expectedAdapter string, cfg config.Config, report inspectImpactJSONPayload, baseline storage.ImpactBaselineRecord, hasBaseline, corruptBaseline bool) inspectImpactJSONPayload {
	report.Adapter = expectedAdapter
	report.Modules = []string{"."}
	if report.Mode == "off" {
		report.FallbackReason = "impact selection disabled by configuration (tests.impact mode=off)"
		return report
	}
	if corruptBaseline {
		report.FallbackReason = "impact baseline unreadable or schema mismatch; run bare `dfs-cli run` to rebuild"
		return report
	}
	if hasBaseline {
		report.BaselineSource = "impact_baseline"
		report.BaselineTree = shortImpactHash(baseline.Tree)
	}
	adapter, scriptMatched, mismatch := resolveNodeImpactAdapter(root, cfg)
	if mismatch != "" {
		report.FallbackReason = mismatch
		return report
	}
	if adapter == "" {
		report.FallbackReason = "mixed or unknown project; graph probe skipped"
		return report
	}
	report.Adapter = adapter
	if !inspectMultilangBaselinePrecheck(&report, adapter, baseline, hasBaseline, corruptBaseline) {
		return report
	}
	if eligible, reason := engine.NodeCommandAllowlisted(cfg.TestCommand, adapter, scriptMatched); !eligible {
		report.FallbackReason = reason
		return report
	}
	if report.Mode == "auto" && adapter == "vitest" {
		_, _, ver, ok, reason := resolveLocalVitestNodeEntry(root)
		if !ok {
			report.FallbackReason = reason
			return report
		}
		if !isVitestMajorAtLeast3(ver) {
			report.FallbackReason = "vitest >= 3.0 required for auto-mode impact selection"
			return report
		}
	}
	runner, runnerVersion, runnerOK, runnerReason := resolveLocalNodeRunner(root, adapter)
	if !runnerOK {
		report.FallbackReason = runnerReason
		return report
	}
	diffRes, diffOK := git.DiffWorktreeFromTreeReadOnly(root, baseline.Tree, true)
	if !diffOK {
		report.FallbackReason = "cannot diff impact baseline tree against worktree"
		return report
	}
	report.CurrentTree = shortImpactHash(diffRes.CurrentTree)
	report.ChangedFilesCount = len(diffRes.Changes)
	report.TotalTestable = baseline.TotalTestable
	if reuse.DisabledByCI(os.Environ()) {
		report.FallbackReason = "CI environment disables impact selection"
		return report
	}
	fingerprint, fpParts, fpOK := nodeImpactFingerprintWithBlobs(context.Background(), root, diffRes.Blobs, adapter, runnerVersion, cfg, cfg.TestCommand, time.Now().Add(impactProbeTimeout))
	if !fpOK {
		report.FallbackReason = "cannot probe Node toolchain inputs"
		return report
	}
	cacheState := loadUnitCacheStateSilent(gitDir)
	if len(cacheState.LastFailedUnits) == 0 && len(cfg.Impact.AlwaysRun) == 0 {
		if _, hit := reuse.LookupFullPass(cacheState, diffRes.CurrentTree, fingerprint); hit {
			report.Decision = "reuse_full"
			return report
		}
	}
	if baseline.Fingerprint != fingerprint {
		oldParts := storageToReuseFingerprintParts(baseline.FingerprintParts)
		report.FallbackReason = reuse.DescribeFingerprintChange(oldParts, fpParts, cfg.Cache.EnvKeysSet)
		applyChangedEnvDiagnostics(&report, oldParts, fpParts)
		return report
	}
	if len(diffRes.Changes) == 0 {
		report.FallbackReason = "no changed paths since baseline"
		return report
	}
	changes := make([]testplan.TreeChange, len(diffRes.Changes))
	changedFiles := make([]string, 0, len(diffRes.Changes))
	for i, c := range diffRes.Changes {
		changes[i] = testplan.TreeChange{Status: c.Status, Path: c.Path}
		status := strings.ToUpper(strings.TrimSpace(c.Status))
		if strings.HasPrefix(status, "D") {
			report.FallbackReason = "deleted file changed: " + c.Path
			return report
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			report.FallbackReason = "renamed/copied file changed: " + c.Path
			return report
		}
		changedFiles = append(changedFiles, c.Path)
	}
	// Use an isolated OS temp directory so read-only inspect never writes to gitDir.
	tmpDir, err := os.MkdirTemp("", "dfs-vitest-inspect-")
	if err != nil {
		report.FallbackReason = "cannot create temporary directory for node list probe"
		return report
	}
	defer os.RemoveAll(tmpDir)

	related, relatedOK, relatedErr, canceled := runNodeListProbe(context.Background(), root, tmpDir, runner, adapter, changedFiles, effectiveTestBaseEnv(cfg, os.Environ()), time.Now().Add(nodeProbeTimeout))
	if canceled {
		report.FallbackReason = "node list probe canceled"
		return report
	}
	sel := testplan.SelectNodeImpact(testplan.NodeImpactInput{
		Adapter:          adapter,
		Changes:          changes,
		ChangeOK:         true,
		RelatedFiles:     related,
		RelatedOK:        relatedOK,
		RelatedError:     relatedErr,
		TotalTestable:    baseline.TotalTestable,
		KnownTestFiles:   baseline.TestFiles,
		SharedPaths:      append([]string(nil), cfg.Scopes.SharedPaths...),
		Triggers:         triggerRulesFromConfig(cfg.Impact.Triggers),
		AlwaysRun:        append([]string(nil), cfg.Impact.AlwaysRun...),
		LastFailedUnits:  append([]string(nil), cacheState.LastFailedUnits...),
		MaxAffectedRatio: cfg.Impact.MaxAffectedRatio,
		AutoMode:         report.Mode == "auto",
	})
	if sel.Fallback {
		report.FallbackReason = sel.FallbackReason
		return report
	}
	if adapter == "vitest" {
		for _, u := range sel.Units {
			if hasVitestRegexMeta(u.ID) {
				report.FallbackReason = "vitest path contains regex metacharacters: " + u.ID
				return report
			}
		}
	}
	report.Decision = "impact"
	report.TotalTestable = sel.TotalTestable
	report.SelectedCount = len(sel.Units)
	report.RunCount = len(sel.Units)
	report.ReuseCount = 0
	if len(sel.MatchedTriggers) > 0 {
		report.MatchedTriggers = make([]string, len(sel.MatchedTriggers))
		for i, trig := range sel.MatchedTriggers {
			report.MatchedTriggers[i] = sanitizeImpactText(trig)
		}
	}
	for _, u := range sel.Units {
		// Black-box Node adapters never cache per-file UnitProof entries (ADR-0007).
		report.Units = append(report.Units, inspectImpactUnitJSON{
			ID:        sanitizeImpactText(u.ID),
			ModuleDir: ".",
			Action:    "execute",
			Cacheable: false,
			Reason:    sanitizeImpactText(u.Reason),
		})
	}
	return report
}
