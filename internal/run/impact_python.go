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
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func savePythonImpactBaselineAfterFull(ctx context.Context, root, gitDir, tree, fingerprint string, fpParts reuse.FingerprintParts, verifiedAt, version string, maxEntries int, saveBaseline bool) {
	if saveBaseline && ctx.Err() == nil {
		if blobs, ok := git.TreeBlobHashes(root, tree); ok {
			if sources, _, readOK := readPythonSources(root, blobs); readOK {
				if snap, _, snapOK := testplan.BuildPythonGraphSnapshot(sources); snapOK && snap.TotalTestable > 0 {
					if err := storage.SaveImpactBaseline(
						storage.ImpactBaselinePath(gitDir),
						pythonSnapshotToBaseline(tree, fingerprint, fpParts, verifiedAt, snap),
					); err != nil {
						recordRunEvent(gitDir, storage.CLIEventImpactFallback, version, "python baseline save skipped: "+err.Error())
					}
				}
			}
		}
	}
	state := loadUnitCacheStateSilent(gitDir)
	reuse.UpsertFullPass(&state, tree, fingerprint, verifiedAt, maxEntries)
	state.LastFailedUnits = nil
	_ = storage.SaveUnitCache(storage.UnitCachePath(gitDir), reuseToStorageUnitCache(state))
}

func runPythonFullWithBaseline(ctx context.Context, root, gitDir string, cfg config.Config, plan testplan.Plan, initialTree, fingerprint string, fpParts reuse.FingerprintParts, fallbackReason string, saveBaseline bool, timeout time.Duration, deadline time.Time, invocations []invocation, options Options) Result {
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
	combined, exitCode, _ := aggregateResults(results, invocations)
	if exitCode != 0 {
		err := persistFailureCache(gitDir, initialTree, nil)
		reason := fmt.Sprintf("run: `%s` exited %d.", strings.Join(plan.Argv, " "), exitCode)
		if exitCode == 5 {
			reason = fmt.Sprintf("run: zero test cases executed — pytest collected nothing (exit 5) for `%s` (#104).", strings.Join(plan.Argv, " "))
		}
		res := blockedWithTail(combined, reason, "fix the failure above, then re-run `dfs-cli run`.")
		res.Notice = fallbackReason
		res.ImpactFallback = fallbackReason != ""
		return appendCacheInvalidationErr(res, err)
	}
	if emptyReason := runEvidence(results); emptyReason != "" {
		err := persistFailureCache(gitDir, initialTree, nil)
		res := blockedWithTail(combined, fmt.Sprintf("run: zero test cases executed — %s.", emptyReason), "point the target at real tests; an empty run is not a pass.")
		res.Notice = fallbackReason
		res.ImpactFallback = fallbackReason != ""
		return appendCacheInvalidationErr(res, err)
	}
	finalTree, ok := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
	if !ok {
		return blockedWithTail(combined, "run: cannot compute the worktree tree hash.", "check that `git add -A` / `git write-tree` work in this repo.")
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
		Runner:       "pytest",
		Command:      plan.Argv,
		BaselineTree: initialTree,
	})
	if recFail != nil {
		return *recFail
	}
	if fingerprint == "" && saveBaseline && options.autoMode() {
		if fp, parts, fpOK := pythonImpactFingerprint(ctx, root, initialTree, cfg, plan.Argv, deadline); fpOK {
			fingerprint, fpParts = fp, parts
		}
	}
	if fingerprint != "" {
		savePythonImpactBaselineAfterFull(ctx, root, gitDir, initialTree, fingerprint, fpParts, record.VerifiedAt, options.Version, maxFullEntriesForConfig(cfg), saveBaseline)
	}
	recordOutputSNRFallback(root, options.Version, "pytest", combined)
	diagNote := checkUnmatchedDiffRunner(root, options.Version, "pytest", options.worktreeChanges)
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
		Runner:         "pytest",
		BaselineTree:   initialTree,
	}
}

func runPythonImpactAndCache(ctx context.Context, root string, cfg config.Config, plan testplan.Plan, initialTree string, timeout time.Duration, deadline time.Time, invocations []invocation, options Options) (Result, bool) {
	if ctx.Err() != nil {
		return contextInterruptedResult(ctx, timeout), true
	}
	gitDir, ok := options.resolvedGitDir(root)
	if !ok {
		return Result{}, false
	}
	pyOK, mismatch := resolvePythonImpactAdapter(root, cfg)
	if mismatch != "" {
		if cfg.Impact.Enabled {
			return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, mismatch, false, timeout, deadline, invocations, options), true
		}
		return Result{}, false
	}
	if !pyOK {
		return Result{}, false
	}
	// Check canonical command eligibility BEFORE cache lookup or writing FullEntries.
	if eligible, reason := engine.PythonCommandAllowlisted(plan.Argv); !eligible {
		if options.autoMode() && !cfg.Cache.Configured {
			return Result{}, false
		}
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, reason, false, timeout, deadline, invocations, options), true
	}
	if isColdAutoState(gitDir, options) && !options.Fresh {
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, "", true, timeout, deadline, invocations, options), true
	}
	probeStart := time.Now()
	fingerprint, fpParts, fpOK := pythonImpactFingerprint(ctx, root, initialTree, cfg, plan.Argv, deadline)
	options.stats.addProbe(probeStart)
	if ctx.Err() != nil {
		return contextInterruptedResult(ctx, timeout), true
	}
	if !fpOK {
		if cfg.Impact.IsReviewed() {
			return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, "cannot probe Python/pytest toolchain inputs", false, timeout, deadline, invocations, options), true
		}
		return Result{}, false
	}
	isCI := reuse.DisabledByCI(os.Environ())
	impactActive := cfg.Impact.IsReviewed() || options.autoMode()
	cacheState := loadUnitCacheStateWithTelemetry(gitDir, options.Version)

	// 1. Multi-entry full-suite LRU hit (requires no pending failures or always_run, #116).
	if !options.Fresh && !isCI && len(cacheState.LastFailedUnits) == 0 && (!impactActive || len(cfg.Impact.AlwaysRun) == 0) {
		if ts, hit := reuse.LookupFullPass(cacheState, initialTree, fingerprint); hit {
			currentTree, treeOK := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
			if !treeOK {
				return blockedWithTail("", "run: cannot compute the worktree tree hash.", "check that `git add -A` / `git write-tree` work in this repo."), true
			}
			if currentTree == initialTree {
				reuse.UpsertFullPass(&cacheState, initialTree, fingerprint, ts, maxFullEntriesForConfig(cfg))
				_ = storage.SaveUnitCache(storage.UnitCachePath(gitDir), reuseToStorageUnitCache(cacheState))
				if _, failure := recordPassEvidenceWithGitDir(gitDir, root, "", receipt.PassEvidence{
					TreeHash:     initialTree,
					Target:       "all",
					VerifiedAt:   ts,
					Source:       receipt.ProvenanceReused,
					Runner:       "pytest",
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
					Runner:       "pytest",
					BaselineTree: initialTree,
				}, true
			}
		}
	}

	if !impactActive {
		reason := ""
		if options.Fresh {
			reason = "fresh run bypasses cache"
		} else if isCI {
			reason = "CI environment disables cache"
		}
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, reason, false, timeout, deadline, invocations, options), true
	}
	if options.Fresh {
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "fresh run bypasses impact selection", true, timeout, deadline, invocations, options), true
	}
	if isCI {
		reason := "CI environment disables impact selection"
		if options.autoMode() {
			reason = ""
		}
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, reason, true, timeout, deadline, invocations, options), true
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
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, reason, true, timeout, deadline, invocations, options), true
	}
	if baseline.Adapter != "pytest" {
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "impact baseline adapter changed", true, timeout, deadline, invocations, options), true
	}
	if baseline.Fingerprint != fingerprint {
		reason := reuse.DescribeFingerprintChange(storageToReuseFingerprintParts(baseline.FingerprintParts), fpParts, cfg.Cache.EnvKeysSet)
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, reason, true, timeout, deadline, invocations, options), true
	}
	rawChanges, diffOK := git.DiffTreeStatus(root, baseline.Tree, initialTree)
	if !diffOK {
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "cannot diff impact baseline tree against worktree", true, timeout, deadline, invocations, options), true
	}
	if len(rawChanges) == 0 {
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "no changed paths since baseline", true, timeout, deadline, invocations, options), true
	}
	blobs, blobsOK := git.TreeBlobHashes(root, initialTree)
	if !blobsOK {
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "cannot read worktree blob hashes", true, timeout, deadline, invocations, options), true
	}
	sources, readErr, readOK := readPythonSources(root, blobs)
	if !readOK {
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, readErr, true, timeout, deadline, invocations, options), true
	}
	newSnap, snapErr, snapOK := testplan.BuildPythonGraphSnapshot(sources)
	if !snapOK {
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, snapErr, true, timeout, deadline, invocations, options), true
	}
	changes := make([]testplan.TreeChange, len(rawChanges))
	for i, c := range rawChanges {
		changes[i] = testplan.TreeChange{Status: c.Status, Path: c.Path}
	}
	oldSnap := baselineToPythonSnapshot(baseline)
	selectStart := time.Now()
	decision := testplan.SelectPythonImpact(testplan.PythonImpactInput{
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
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, decision.FallbackReason, true, timeout, deadline, invocations, options), true
	}

	failedSet := make(map[string]bool, len(cacheState.LastFailedUnits))
	for _, id := range cacheState.LastFailedUnits {
		failedSet[id] = true
	}
	reusedIDs := make([]string, 0)
	toRunUnits := make([]testplan.SelectedUnit, 0, len(decision.Units))
	toRunIDs := make([]string, 0, len(decision.Units))
	unitHashes := make(map[string]string, len(decision.Units))

	for _, unit := range decision.Units {
		hash := pythonUnitHash(unit, plan.Argv, initialTree, newSnap, blobs)
		unitHashes[unit.ID] = hash
		if unit.Cacheable && !failedSet[unit.ID] {
			if _, hit := reuse.LookupUnitPass(cacheState, unit.ID, baseline.Tree, fingerprint, hash, unit.Cacheable); hit {
				reusedIDs = append(reusedIDs, unit.ID)
				continue
			}
		}
		toRunUnits = append(toRunUnits, unit)
		toRunIDs = append(toRunIDs, unit.ID)
	}

	options.stats.setUnits(len(decision.Units), len(toRunIDs), len(reusedIDs), decision.TotalTestable)
	scopeLabel := fmt.Sprintf("impact:%d/%d", len(decision.Units), decision.TotalTestable)
	if len(toRunUnits) == 0 {
		options.stats.setStrategy(storage.RunStrategyImpactReused)
		finalTree, treeOK := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
		if !treeOK {
			return blockedWithTail("", "run: cannot compute the worktree tree hash.", "check that `git add -A` / `git write-tree` work in this repo."), true
		}
		if finalTree != initialTree {
			return changedTreeResult("", "run: worktree changed during cache check; no new receipt was issued.",
				"stop concurrent edits or tracked output writes, then re-run `dfs-cli run`."), true
		}
		summary := &receipt.ImpactSummary{
			Ran:      0,
			Reused:   len(reusedIDs),
			Total:    decision.TotalTestable,
			Units:    reusedIDs,
			Triggers: decision.MatchedTriggers,
		}
		if _, failure := recordPassEvidenceWithGitDir(gitDir, root, "", receipt.PassEvidence{
			TreeHash:      initialTree,
			Target:        scopeLabel,
			VerifiedAt:    nowUTC(),
			Source:        receipt.ProvenanceReused,
			Runner:        "pytest",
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
			Runner:        "pytest",
			BaselineTree:  baseline.Tree,
			ImpactSummary: summary,
		}, true
	}

	tmpFile, err := os.CreateTemp(gitDir, pythonReportTempPattern)
	if err != nil {
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "cannot create ephemeral JUnit XML report file", true, timeout, deadline, invocations, options), true
	}
	reportPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(reportPath)

	argv := append(append([]string(nil), plan.Argv...), "--junitxml="+reportPath)
	argv = append(argv, toRunIDs...)
	if argvByteLen(argv) > maxNodeArgvBytes {
		return runPythonFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, "impact run command exceeds 16 KiB argv limit", true, timeout, deadline, invocations, options), true
	}

	reqTimeout := time.Duration(0)
	if timeout > 0 {
		rem := time.Until(deadline)
		if rem <= 0 {
			invErr := persistFailureCache(gitDir, initialTree, toRunIDs)
			return appendCacheInvalidationErr(timeoutBlocked("", timeout, nil), invErr), true
		}
		reqTimeout = rem
	}
	if len(reusedIDs) > 0 {
		options.stats.setStrategy(storage.RunStrategyImpactMixed)
	} else {
		options.stats.setStrategy(storage.RunStrategyImpactExecuted)
	}
	proc, startErr := timedProcessRun(ctx, options.stats, withHeartbeat(process.Request{
		Argv: argv, Dir: root, Env: engine.SpawnEnv(root, argv, options.baseEnv()), Timeout: reqTimeout,
	}, options, argv), false)
	if startErr != nil {
		invErr := persistFailureCache(gitDir, initialTree, toRunIDs)
		return appendCacheInvalidationErr(blocked("run: could not start pytest — "+startErr.Error(), "check your local pytest runner and re-run `dfs-cli run`."), invErr), true
	}
	if proc.Outcome == process.OutcomeTimedOut {
		invErr := persistFailureCache(gitDir, initialTree, toRunIDs)
		return appendCacheInvalidationErr(timeoutBlocked(resultOutput(proc), timeout, proc.CleanupError), invErr), true
	}
	if proc.Outcome == process.OutcomeCanceled {
		invErr := persistFailureCache(gitDir, initialTree, toRunIDs)
		reason := "run: canceled; no new receipt was issued."
		if proc.CleanupError != nil {
			reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
		}
		return appendCacheInvalidationErr(blockedWithTail(resultOutput(proc), reason, "re-run `dfs-cli run` when ready."), invErr), true
	}
	if proc.CleanupError != nil {
		invErr := persistFailureCache(gitDir, initialTree, toRunIDs)
		return appendCacheInvalidationErr(blockedWithTail(resultOutput(proc), "run: process-tree cleanup incomplete — "+proc.CleanupError.Error()+".",
			"check for leftover test processes, then re-run `dfs-cli run`."), invErr), true
	}

	tail := resultOutput(proc)
	if proc.ExitCode != 0 {
		failedIDs := failedPythonUnitsFromReport(root, reportPath, toRunIDs)
		invErr := persistFailureCache(gitDir, initialTree, failedIDs)
		reason := fmt.Sprintf("run: impact test failed in %s (exit %d).", strings.Join(failedIDs, ", "), proc.ExitCode)
		if proc.ExitCode == 5 {
			reason = fmt.Sprintf("run: zero test cases executed — pytest collected nothing (exit 5) for %s (#104).", strings.Join(toRunIDs, ", "))
		}
		return appendCacheInvalidationErr(blockedWithTail(tail, reason, "fix the failure above, then re-run `dfs-cli run`."), invErr), true
	}

	rawReport, reportOK := readBoundedReport(reportPath)
	if !reportOK {
		invErr := persistFailureCache(gitDir, initialTree, toRunIDs)
		return appendCacheInvalidationErr(blockedWithTail(tail, "run: zero test cases executed — missing or unreadable pytest JUnit XML report (#104).",
			"ensure pytest supports --junitxml and writes a readable report."), invErr), true
	}
	ev, parseOK := engine.ParsePytestJUnitXML(rawReport)
	if !parseOK || !ev.Success || ev.TotalPassed <= 0 {
		invErr := persistFailureCache(gitDir, initialTree, toRunIDs)
		return appendCacheInvalidationErr(blockedWithTail(tail, "run: zero test cases executed — invalid or empty pytest JUnit XML report (#104).",
			"add real tests and verify pytest emits positive pass counts."), invErr), true
	}

	passedCounts := make(map[string]int, len(toRunIDs))
	passedSet := make(map[string]bool, len(toRunIDs))
	for _, id := range toRunIDs {
		f, exists := matchPythonFileEvidence(root, ev, id)
		if !exists || !f.OK || f.Failed > 0 || f.Passed <= 0 {
			invErr := persistFailureCache(gitDir, initialTree, []string{id})
			return appendCacheInvalidationErr(blockedWithTail(tail, fmt.Sprintf("run: zero test cases executed in selected test file %s (#104).", id),
				"add real tests or remove the empty file from impact triggers/always_run."), invErr), true
		}
		passedCounts[id] = f.Passed
		passedSet[id] = true
	}

	finalTree, treeOK := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
	if !treeOK {
		return blockedWithTail(tail, "run: cannot compute the worktree tree hash.", "check that `git add -A` / `git write-tree` work in this repo."), true
	}
	if finalTree != initialTree {
		return changedTreeResult(tail, "run: worktree changed while tests were running; no new receipt was issued.",
			"stop concurrent edits or tracked output writes, then re-run `dfs-cli run`."), true
	}

	source := receipt.ProvenanceExecuted
	if len(reusedIDs) > 0 {
		source = receipt.ProvenanceMixed
	}
	allUnits := append(append([]string(nil), reusedIDs...), toRunIDs...)
	summary := &receipt.ImpactSummary{
		Ran:      len(toRunIDs),
		Reused:   len(reusedIDs),
		Total:    decision.TotalTestable,
		Units:    allUnits,
		Triggers: decision.MatchedTriggers,
	}
	verifiedAt := nowUTC()
	if _, failure := recordPassEvidenceWithGitDir(gitDir, root, tail, receipt.PassEvidence{
		TreeHash:      initialTree,
		Target:        scopeLabel,
		VerifiedAt:    verifiedAt,
		Source:        source,
		Runner:        "pytest",
		Command:       plan.Argv,
		BaselineTree:  baseline.Tree,
		ImpactSummary: summary,
	}); failure != nil {
		return *failure, true
	}
	unitPasses := make(map[string]reuse.UnitProof, len(toRunUnits))
	for _, unit := range toRunUnits {
		if unit.Cacheable {
			unitPasses[unit.ID] = reuse.UnitProof{
				BaselineTree: baseline.Tree,
				Fingerprint:  fingerprint,
				UnitHash:     unitHashes[unit.ID],
				PassedCount:  passedCounts[unit.ID],
				VerifiedAt:   verifiedAt,
			}
		}
	}
	if len(unitPasses) > 0 {
		reuse.RecordUnitPasses(&cacheState, unitPasses)
	}
	clearPassedFromLastFailed(&cacheState, passedSet)
	_ = storage.SaveUnitCache(storage.UnitCachePath(gitDir), reuseToStorageUnitCache(cacheState))

	return Result{
		ExitCode:      0,
		Kind:          KindVerified,
		Tail:          tail,
		Scope:         scopeLabel,
		TreeHash:      initialTree,
		Source:        source,
		Runner:        "pytest",
		BaselineTree:  baseline.Tree,
		ImpactSummary: summary,
	}, true
}
