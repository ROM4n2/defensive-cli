package run

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func runFullWithImpactBaseline(ctx context.Context, root, gitDir string, cfg config.Config, plan testplan.Plan, initialTree, fingerprint string, fpParts reuse.FingerprintParts, fallbackReason string, saveBaseline bool, timeout time.Duration, deadline time.Time, invocations []invocation, options Options) Result {
	if (cfg.Impact.IsReviewed() || options.autoMode()) && fallbackReason != "" {
		options.stats.setFallback(fallbackReason)
		recordRunEvent(gitDir, storage.CLIEventImpactFallback, options.Version, fallbackReason)
	}
	results, failure := executeInvocations(ctx, root, invocations, timeout, deadline, options)
	if failure != nil {
		err := persistFailureCache(gitDir, initialTree, nil)
		failure.Notice = fallbackReason
		failure.ImpactFallback = fallbackReason != ""
		return appendCacheInvalidationErr(*failure, err)
	}
	combined, exitCode, failedModules := aggregateResults(results, invocations)
	if exitCode != 0 {
		failedIDs := failedPackagesFromStream(results[0].Stdout, nil)
		err := persistFailureCache(gitDir, initialTree, failedIDs)
		reason := fmt.Sprintf("run: `%s` exited %d.", strings.Join(plan.Argv, " "), exitCode)
		if len(failedModules) > 0 {
			reason = fmt.Sprintf("run: go test failed in module(s): %s (exit %d).", strings.Join(failedModules, ", "), exitCode)
		}
		res := blockedWithTail(combined, reason, "fix the failure above, then re-run `dfs-cli run`.")
		res.Notice = fallbackReason
		res.ImpactFallback = fallbackReason != ""
		return appendCacheInvalidationErr(res, err)
	}
	emptyReason := runEvidence(results)
	if emptyReason != "" {
		err := persistFailureCache(gitDir, initialTree, nil)
		res := blockedWithTail(combined, fmt.Sprintf("run: zero test cases executed — %s.", emptyReason),
			"point the target at real tests; an empty run is not a pass.")
		res.Notice = fallbackReason
		res.ImpactFallback = fallbackReason != ""
		return appendCacheInvalidationErr(res, err)
	}
	if fullImpactUsesNativeCache(results) {
		err := persistFailureCache(gitDir, initialTree, nil)
		res := blockedWithTail(combined, "run: native Go test returned cached results; no fresh receipt was issued.",
			"configure a real uncached go test command with -count=1, then re-run `dfs-cli run`.")
		res.Notice = fallbackReason
		res.ImpactFallback = fallbackReason != ""
		return appendCacheInvalidationErr(res, err)
	}
	finalTree, ok := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
	if !ok {
		return blockedWithTail(combined, "run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo.")
	}
	if finalTree != initialTree {
		return changedTreeResult(combined, "run: worktree changed while tests were running; no new receipt was issued.",
			"stop concurrent edits or tracked output writes, then re-run `dfs-cli run`.")
	}
	record, recFail := recordPassEvidenceWithGitDir(gitDir, root, combined, receipt.PassEvidence{
		TreeHash:     initialTree,
		Target:       "all",
		VerifiedAt:   nowUTC(),
		Source:       receipt.ProvenanceExecuted,
		Runner:       "go",
		Command:      plan.Argv,
		BaselineTree: initialTree,
	})
	if recFail != nil {
		return *recFail
	}
	if fingerprint != "" {
		saveImpactBaselineAfterFull(ctx, root, gitDir, initialTree, fingerprint, fpParts, record.VerifiedAt, maxFullEntriesForConfig(cfg), saveBaseline, moduleLabelsFromInvocations(invocations)...)
	}
	recordOutputSNRFallback(root, options.Version, "go", combined)
	diagNote := checkUnmatchedDiffRunner(root, options.Version, "go", options.worktreeChanges)
	return Result{
		ExitCode:       0,
		Kind:           KindVerified,
		Tail:           combined,
		Scope:          "all",
		TreeHash:       initialTree,
		Notice:         fallbackReason,
		DiagNote:       diagNote,
		ImpactFallback: fallbackReason != "",
		Source:         receipt.ProvenanceExecuted,
		Runner:         "go",
		BaselineTree:   initialTree,
	}
}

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
		if !isRegularFile(root, "go.mod") || !engine.IsGoTest(plan.Argv) {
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
	if !isRegularFile(root, "go.mod") || !engine.IsGoTest(plan.Argv) {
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
	probeStart := time.Now()
	fingerprint, fpParts, fpOK := impactFingerprintWithSession(root, cfg, freshInvocations, deadline, options.snapshot)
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
					TreeHash:     initialTree,
					Target:       "all",
					VerifiedAt:   ts,
					Source:       receipt.ProvenanceReused,
					Runner:       "go",
					Command:      plan.Argv,
					BaselineTree: initialTree,
				}); failure != nil {
					return *failure, true
				}
				return Result{
					ExitCode:     0,
					Kind:         KindReused,
					Scope:        "all",
					TreeHash:     initialTree,
					Source:       receipt.ProvenanceReused,
					Runner:       "go",
					BaselineTree: initialTree,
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
	type pendingUnit struct {
		unit testplan.SelectedUnit
		hash string
	}
	var toRun []pendingUnit
	var reusedIDs []string
	allUnitIDs := make([]string, 0, len(decision.Units))
	for _, u := range decision.Units {
		allUnitIDs = append(allUnitIDs, u.ID)
		if !u.Cacheable {
			toRun = append(toRun, pendingUnit{unit: u})
			continue
		}
		unitHash := impactUnitHash(u, initialTree, newSnap, blobs)
		if _, hit := reuse.LookupUnitPass(cacheState, u.ID, baseline.Tree, fingerprint, unitHash, true); hit {
			reusedIDs = append(reusedIDs, u.ID)
			continue
		}
		toRun = append(toRun, pendingUnit{unit: u, hash: unitHash})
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
			TreeHash:      initialTree,
			Target:        scopeLabel,
			VerifiedAt:    nowUTC(),
			Source:        receipt.ProvenanceReused,
			Runner:        "go",
			Command:       plan.Argv,
			BaselineTree:  baseline.Tree,
			ImpactSummary: summary,
		}); failure != nil {
			return *failure, true
		}
		return Result{
			ExitCode:      0,
			Kind:          KindReused,
			Scope:         scopeLabel,
			TreeHash:      initialTree,
			Source:        receipt.ProvenanceReused,
			Runner:        "go",
			BaselineTree:  baseline.Tree,
			ImpactSummary: summary,
		}, true
	}

	toRunIDs := make([]string, len(toRun))
	grouped := make(map[string][]string)
	for i, p := range toRun {
		toRunIDs[i] = p.unit.ID
		grouped[p.unit.ModuleDir] = append(grouped[p.unit.ModuleDir], p.unit.ID)
	}
	groupKeys := make([]string, 0, len(grouped))
	for k := range grouped {
		groupKeys = append(groupKeys, k)
	}
	sort.Slice(groupKeys, func(i, j int) bool {
		if groupKeys[i] == "" {
			return true
		}
		if groupKeys[j] == "" {
			return false
		}
		return groupKeys[i] < groupKeys[j]
	})

	groupInvocations := make([]invocation, 0, len(groupKeys))
	for _, modDir := range groupKeys {
		ids := grouped[modDir]
		sort.Strings(ids)
		argv := make([]string, 0, len(ids)+6)
		if modDir != "" {
			argv = append(argv, "go", "-C", modDir, "test", "-json", "-count=1")
		} else {
			argv = append(argv, "go", "test", "-json", "-count=1")
		}
		argv = append(argv, ids...)
		groupInvocations = append(groupInvocations, invocation{Argv: argv, Label: modDir})
	}

	results := make([]process.Result, 0, len(groupInvocations))
	for _, ginv := range groupInvocations {
		reqTimeout := time.Duration(0)
		if timeout > 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				err := persistFailureCache(gitDir, initialTree, toRunIDs)
				return appendCacheInvalidationErr(timeoutBlocked(combineResults(results, groupInvocations), timeout, nil), err), true
			}
			reqTimeout = remaining
		}
		env := engine.SpawnEnv(root, ginv.Argv, options.baseEnv())
		proc, startErr := timedProcessRun(ctx, options.stats, withHeartbeat(process.Request{
			Argv: ginv.Argv, Dir: root, Env: env, Timeout: reqTimeout,
		}, options, ginv.Argv), false)
		if startErr != nil {
			err := persistFailureCache(gitDir, initialTree, toRunIDs)
			return appendCacheInvalidationErr(blocked("run: could not start go test — "+startErr.Error(), "check your Go toolchain and re-run `dfs-cli run`."), err), true
		}
		if proc.Outcome == process.OutcomeTimedOut {
			recordCleanupIncomplete(root, options.Version, proc.CleanupError)
			err := persistFailureCache(gitDir, initialTree, toRunIDs)
			return appendCacheInvalidationErr(timeoutBlocked(combineResults(append(results, proc), groupInvocations), timeout, proc.CleanupError), err), true
		}
		if proc.Outcome == process.OutcomeCanceled {
			err := persistFailureCache(gitDir, initialTree, toRunIDs)
			reason := "run: canceled; no new receipt was issued."
			if proc.CleanupError != nil {
				recordCleanupIncomplete(root, options.Version, proc.CleanupError)
				reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
			}
			return appendCacheInvalidationErr(blockedWithTail(combineResults(append(results, proc), groupInvocations), reason, "re-run `dfs-cli run` when ready."), err), true
		}
		if proc.CleanupError != nil {
			recordCleanupIncomplete(root, options.Version, proc.CleanupError)
			err := persistFailureCache(gitDir, initialTree, toRunIDs)
			return appendCacheInvalidationErr(blockedWithTail(combineResults(append(results, proc), groupInvocations), "run: process-tree cleanup incomplete — "+proc.CleanupError.Error()+".",
				"check for leftover test processes, then re-run `dfs-cli run`."), err), true
		}
		results = append(results, proc)
	}

	tail, exitCode, _ := aggregateResults(results, groupInvocations)
	if exitCode != 0 {
		failedSet := make(map[string]bool)
		var failedIDs []string
		for i, proc := range results {
			if proc.ExitCode == 0 {
				continue
			}
			for _, id := range failedPackagesFromStream(proc.Stdout, grouped[groupInvocations[i].Label]) {
				if !failedSet[id] {
					failedSet[id] = true
					failedIDs = append(failedIDs, id)
				}
			}
		}
		sort.Strings(failedIDs)
		err := persistFailureCache(gitDir, initialTree, failedIDs)
		return appendCacheInvalidationErr(blockedWithTail(tail, fmt.Sprintf("run: impact test failed in %s (exit %d).", strings.Join(failedIDs, ", "), exitCode),
			"fix the failure above, then re-run `dfs-cli run`."), err), true
	}
	pkgEv := make(map[string]engine.GoPackageEvidence)
	for _, proc := range results {
		groupEv, streamOK := engine.NativeGoPackageEvidence(proc.Stdout)
		if !streamOK {
			err := persistFailureCache(gitDir, initialTree, toRunIDs)
			return appendCacheInvalidationErr(blockedWithTail(tail, fmt.Sprintf("run: zero test cases executed — %s.", engine.NoCompleteGoEvidenceReason),
				"ensure selected packages emit native go test -json events."), err), true
		}
		for id, ev := range groupEv {
			if _, dup := pkgEv[id]; dup {
				err := persistFailureCache(gitDir, initialTree, toRunIDs)
				return appendCacheInvalidationErr(blockedWithTail(tail, fmt.Sprintf("run: duplicate native test evidence for package %s.", id),
					"ensure import paths are unique across modules."), err), true
			}
			pkgEv[id] = ev
		}
	}
	verifiedAt := nowUTC()
	newProofs := make(map[string]reuse.UnitProof)
	passedSet := make(map[string]bool, len(toRun))
	for _, p := range toRun {
		ev, exists := pkgEv[p.unit.ID]
		if !exists || !ev.OK || ev.Failed || ev.Cached || ev.Passed <= 0 {
			err := persistFailureCache(gitDir, initialTree, []string{p.unit.ID})
			return appendCacheInvalidationErr(blockedWithTail(tail, fmt.Sprintf("run: zero test cases executed in selected package %s.", p.unit.ID),
				"add real tests or remove the empty package from impact triggers/always_run."), err), true
		}
		passedSet[p.unit.ID] = true
		if p.unit.Cacheable {
			newProofs[p.unit.ID] = reuse.UnitProof{
				BaselineTree: baseline.Tree,
				Fingerprint:  fingerprint,
				UnitHash:     p.hash,
				PassedCount:  ev.Passed,
				VerifiedAt:   verifiedAt,
			}
		}
	}
	finalTree, treeOK := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
	if !treeOK {
		return blockedWithTail(tail, "run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo."), true
	}
	if finalTree != initialTree {
		return changedTreeResult(tail, "run: worktree changed while tests were running; no new receipt was issued.",
			"stop concurrent edits or tracked output writes, then re-run `dfs-cli run`."), true
	}

	source := receipt.ProvenanceExecuted
	if len(reusedIDs) > 0 {
		source = receipt.ProvenanceMixed
	}
	if _, failure := recordPassEvidenceWithGitDir(gitDir, root, tail, receipt.PassEvidence{
		TreeHash:      initialTree,
		Target:        scopeLabel,
		VerifiedAt:    verifiedAt,
		Source:        source,
		Runner:        "go",
		Command:       plan.Argv,
		BaselineTree:  baseline.Tree,
		ImpactSummary: summary,
	}); failure != nil {
		return *failure, true
	}
	reuse.RecordUnitPasses(&cacheState, newProofs)
	clearPassedFromLastFailed(&cacheState, passedSet)
	_ = storage.SaveUnitCache(storage.UnitCachePath(gitDir), reuseToStorageUnitCache(cacheState))

	return Result{
		ExitCode:      0,
		Kind:          KindVerified,
		Tail:          tail,
		Scope:         scopeLabel,
		TreeHash:      initialTree,
		Source:        source,
		Runner:        "go",
		BaselineTree:  baseline.Tree,
		ImpactSummary: summary,
	}, true
}
