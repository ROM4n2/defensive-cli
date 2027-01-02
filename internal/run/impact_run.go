package run

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func isImpactEngine(engineName string) bool {
	switch strings.ToLower(engineName) {
	case "go", "node", "vitest", "jest", "vitest.cmd", "jest.cmd", "pytest":
		return true
	default:
		return false
	}
}

// runWithImpactAndCache implements the opt-in [tests.impact] & [tests.cache]
// tier: bounded multi-entry full cache -> anchored adapter impact selection
// -> fail-closed full fallback refreshing baseline.
func runWithImpactAndCache(ctx context.Context, root string, cfg config.Config, plan testplan.Plan, initialTree string, timeout time.Duration, deadline time.Time, invocations []invocation, options Options) (Result, bool) {
	eng := engine.For(plan.Argv)
	switch cfg.Impact.Adapter {
	case "vitest", "jest":
		return runNodeImpactAndCache(ctx, root, cfg, plan, initialTree, timeout, deadline, invocations, options)
	case "pytest":
		return runPythonImpactAndCache(ctx, root, cfg, plan, initialTree, timeout, deadline, invocations, options)
	case "go":
		if !hasGoProjectRoot(root) || !engine.IsGoTest(plan.Argv) {
			if cfg.Impact.Enabled {
				if gitDir, ok := options.resolvedGitDir(root); ok {
					return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, `configured adapter "go" requires go.mod and a go test command`, false, timeout, deadline, invocations, options), true
				}
			}
			return Result{}, false
		}
	default:
		// "", "auto": require an unambiguous single-project root (ADR-0007).
		if facts, err := config.InspectRoot(root); err == nil && len(facts.Projects) > 1 {
			if cfg.Impact.Enabled {
				if gitDir, ok := options.resolvedGitDir(root); ok {
					return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, "mixed repository requires full suite", false, timeout, deadline, invocations, options), true
				}
			}
			return Result{}, false
		}
		if eng == "pytest" {
			return runPythonImpactAndCache(ctx, root, cfg, plan, initialTree, timeout, deadline, invocations, options)
		}
		if eng != "go" {
			return runNodeImpactAndCache(ctx, root, cfg, plan, initialTree, timeout, deadline, invocations, options)
		}
	}
	if !hasGoProjectRoot(root) || !engine.IsGoTest(plan.Argv) {
		return Result{}, false
	}
	gitDir, ok := options.resolvedGitDir(root)
	if !ok {
		return Result{}, false
	}
	// Custom commands and GOFLAGS are not eligible for the impact/LRU key.
	// Preserve their flags while forcing actual full execution whenever native
	// freshness can be established.
	if !reuse.FullGoCommand(plan.Argv) {
		if options.autoMode() && !cfg.Cache.Configured {
			return Result{}, false
		}
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, "custom go test flags require full run", false, timeout, deadline, fullFallbackInvocations(root, invocations, deadline), options), true
	}
	freshInvocations := uncachedImpactInvocations(invocations)
	goWorkMode, customGoWorkReason := config.GoWorkEnvState(root)
	if goWorkMode == config.GoWorkModeCustom {
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, customGoWorkReason, false, timeout, deadline, fullFallbackInvocations(root, invocations, deadline), options), true
	}
	var validatedWS *validatedGoWork
	if goWorkMode != config.GoWorkModeOff && config.HasValidGoWork(root) {
		wsProbeStart := time.Now()
		var wsReason string
		var wsCanceled bool
		validatedWS, wsReason, wsCanceled = validateGoWorkForModulesCtx(ctx, root, impactProbeTimeout, activeModuleDirsForGoWork(root, cfg, options))
		options.stats.addProbe(wsProbeStart)
		if wsCanceled {
			options.stats.setOutcome(storage.RunOutcomeCanceled)
			return blocked("run: canceled; no new receipt was issued.", "re-run `dfs-cli run` when ready."), true
		}
		if wsReason != "" {
			return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, wsReason, false, timeout, deadline, fullFallbackInvocations(root, invocations, deadline), options), true
		}
	}
	probeStart := time.Now()
	fingerprint, fpParts, fpOK := impactFingerprintWithGoWork(root, cfg, freshInvocations, deadline, options.snapshot, validatedWS)
	options.stats.addProbe(probeStart)
	if !fpOK {
		if options.autoMode() && !cfg.Cache.Configured {
			return Result{}, false
		}
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, "cannot probe Go toolchain inputs", false, timeout, deadline, fullFallbackInvocations(root, invocations, deadline), options), true
	}
	invocations = freshInvocations
	isCI := reuse.DisabledByCI(os.Environ())
	impactActive := cfg.Impact.IsReviewed() || options.autoMode()
	cacheState := loadUnitCacheStateWithTelemetry(gitDir, options.Version)

	// 1. Multi-entry full-suite LRU hit across branch/tree switches.
	// A prior failure and explicitly always-run packages require execution,
	// even when this exact tree already has a historical full proof.
	if !options.Fresh && !isCI && len(cacheState.LastFailedUnits) == 0 &&
		(!impactActive || len(cfg.Impact.AlwaysRun) == 0) {
		if ts, hit := reuse.LookupFullPass(cacheState, initialTree, fingerprint); hit {
			currentTree, treeOK := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
			if !treeOK {
				return blockedWithTail("", "run: cannot compute the worktree tree hash.",
					"check that `git add -A` / `git write-tree` work in this repo."), true
			}
			if currentTree == initialTree {
				reuse.UpsertFullPass(&cacheState, initialTree, fingerprint, ts, maxFullEntriesForConfig(cfg))
				_ = storage.SaveUnitCache(storage.UnitCachePath(gitDir), reuseToStorageUnitCache(cacheState))
				if _, failure := recordPassEvidenceWithGitDir(gitDir, root, "", receipt.PassEvidence{
					TreeHash:       initialTree,
					Target:         "all",
					VerifiedAt:     ts,
					Source:         receipt.ProvenanceReused,
					Runner:         "go",
					Command:        plan.Argv,
					BaselineTree:   initialTree,
					SkippedModules: options.skippedModules,
				}); failure != nil {
					return *failure, true
				}
				return Result{
					ExitCode:       0,
					Kind:           KindReused,
					Scope:          "all",
					TreeHash:       initialTree,
					Source:         receipt.ProvenanceReused,
					Runner:         "go",
					BaselineTree:   initialTree,
					SkippedModules: options.skippedModules,
				}, true
			}
		}
	}

	// Only [tests.cache] enabled (no impact): run full suite and populate FullEntries.
	if !impactActive {
		reason := ""
		if options.Fresh {
			reason = "fresh run bypasses cache"
		} else if isCI {
			reason = "CI environment disables cache"
		}
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, reason, false, timeout, deadline, invocations, options), true
	}

	if options.Fresh {
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "fresh run bypasses impact selection", true, timeout, deadline, invocations, options), true
	}
	if isCI {
		reason := "CI environment disables impact selection"
		if options.autoMode() {
			reason = ""
		}
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, reason, true, timeout, deadline, invocations, options), true
	}
	baselinePath := storage.ImpactBaselinePath(gitDir)
	baseline, baseOK := storage.LoadImpactBaseline(baselinePath)
	if !baseOK {
		reason := "missing or unreadable impact baseline"
		if isExistingRegularFile(baselinePath) {
			recordRunEvent(gitDir, storage.CLIEventCorruptStateDiscarded, options.Version, storage.ImpactBaselineFileName+" unreadable or schema mismatch")
		} else if options.autoMode() {
			reason = ""
		}
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, reason, true, timeout, deadline, invocations, options), true
	}
	if baseline.Fingerprint != fingerprint {
		reason := reuse.DescribeFingerprintChange(storageToReuseFingerprintParts(baseline.FingerprintParts), fpParts, cfg.Cache.EnvKeysSet)
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, reason, true, timeout, deadline, invocations, options), true
	}
	rawChanges, diffOK := git.DiffTreeStatus(root, baseline.Tree, initialTree)
	if !diffOK {
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "cannot diff impact baseline tree against worktree", true, timeout, deadline, invocations, options), true
	}
	if len(rawChanges) == 0 {
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "no changed paths since baseline", true, timeout, deadline, invocations, options), true
	}
	pkgProbeStart := time.Now()
	pkgs, probeReason, canceled := probeImpactPackagesForModulesCtx(ctx, root, moduleLabelsFromInvocations(invocations))
	options.stats.addProbe(pkgProbeStart)
	if canceled {
		options.stats.setOutcome(storage.RunOutcomeCanceled)
		return blocked("run: canceled; no new receipt was issued.", "re-run `dfs-cli run` when ready."), true
	}
	if probeReason != "" {
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, probeReason, true, timeout, deadline, invocations, options), true
	}
	newSnap, snapReason, snapOK := testplan.BuildGoGraphSnapshot(root, pkgs)
	if !snapOK {
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, snapReason, true, timeout, deadline, invocations, options), true
	}
	changes := make([]testplan.TreeChange, len(rawChanges))
	for i, c := range rawChanges {
		changes[i] = testplan.TreeChange{Status: c.Status, Path: c.Path}
	}
	oldSnap := baselineToSnapshot(baseline)
	selectStart := time.Now()
	decision := testplan.SelectGoImpact(testplan.GoImpactInput{
		Changes:          changes,
		ChangeOK:         true,
		OldGraph:         &oldSnap,
		NewGraph:         &newSnap,
		SharedPaths:      append([]string(nil), cfg.Scopes.SharedPaths...),
		Triggers:         triggerRulesFromConfig(cfg.Impact.Triggers),
		AlwaysRun:        append([]string(nil), cfg.Impact.AlwaysRun...),
		LastFailedUnits:  append([]string(nil), cacheState.LastFailedUnits...),
		MaxAffectedRatio: cfg.Impact.MaxAffectedRatio,
		AutoMode:         options.autoMode(),
	})
	options.stats.addSelect(selectStart)
	if decision.Fallback {
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, decision.FallbackReason, true, timeout, deadline, invocations, options), true
	}

	blobs, blobsOK := git.TreeBlobHashes(root, initialTree)
	if !blobsOK {
		return runFullWithImpactBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "cannot read worktree blob hashes", true, timeout, deadline, invocations, options), true
	}
	var toRun []goImpactUnit
	var reusedIDs []string
	allUnitIDs := make([]string, 0, len(decision.Units))
	for _, u := range decision.Units {
		allUnitIDs = append(allUnitIDs, u.ID)
		if !u.Cacheable {
			toRun = append(toRun, goImpactUnit{unit: u})
			continue
		}
		unitHash := impactUnitHash(u, initialTree, newSnap, blobs)
		if _, hit := reuse.LookupUnitPass(cacheState, u.ID, baseline.Tree, fingerprint, unitHash, true); hit {
			reusedIDs = append(reusedIDs, u.ID)
			continue
		}
		toRun = append(toRun, goImpactUnit{unit: u, hash: unitHash})
	}
	scopeLabel := fmt.Sprintf("impact:%d/%d", len(decision.Units), decision.TotalTestable)
	summary := &receipt.ImpactSummary{
		Ran:      len(toRun),
		Reused:   len(reusedIDs),
		Total:    decision.TotalTestable,
		Units:    allUnitIDs,
		Triggers: decision.MatchedTriggers,
	}
	options.stats.setUnits(len(decision.Units), len(toRun), len(reusedIDs), decision.TotalTestable)
	if len(toRun) == 0 {
		options.stats.setStrategy(storage.RunStrategyImpactReused)
	} else if len(reusedIDs) > 0 {
		options.stats.setStrategy(storage.RunStrategyImpactMixed)
	} else {
		options.stats.setStrategy(storage.RunStrategyImpactExecuted)
	}

	if len(toRun) == 0 {
		finalTree, treeOK := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
		if !treeOK || finalTree != initialTree {
			return changedTreeResult("", "run: worktree changed during cache check; no new receipt was issued.",
				"stop concurrent edits, then re-run `dfs-cli run`."), true
		}
		if _, failure := recordPassEvidenceWithGitDir(gitDir, root, "", receipt.PassEvidence{
			TreeHash:       initialTree,
			Target:         scopeLabel,
			VerifiedAt:     nowUTC(),
			Source:         receipt.ProvenanceReused,
			Runner:         "go",
			Command:        plan.Argv,
			BaselineTree:   baseline.Tree,
			ImpactSummary:  summary,
			SkippedModules: options.skippedModules,
		}); failure != nil {
			return *failure, true
		}
		return Result{
			ExitCode:       0,
			Kind:           KindReused,
			Scope:          scopeLabel,
			TreeHash:       initialTree,
			Source:         receipt.ProvenanceReused,
			Runner:         "go",
			BaselineTree:   baseline.Tree,
			ImpactSummary:  summary,
			SkippedModules: options.skippedModules,
		}, true
	}

	toRunIDs, grouped, groupInvocations := buildGoImpactGroupInvocations(toRun)
	results, execFail := executeGoImpactGroups(ctx, root, gitDir, initialTree, timeout, deadline, groupInvocations, toRunIDs, options)
	if execFail != nil {
		return *execFail, true
	}
	return validateAndRecordGoImpactPass(root, gitDir, plan, initialTree, baseline.Tree, fingerprint, scopeLabel, summary, toRun, toRunIDs, reusedIDs, grouped, groupInvocations, results, &cacheState, options), true
}
