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

func saveNodeImpactBaselineAfterFull(ctx context.Context, root, gitDir, tree, fingerprint string, fpParts reuse.FingerprintParts, verifiedAt, adapter string, runner []string, maxEntries int, saveBaseline bool, baseEnv []string, deadline time.Time) {
	if saveBaseline && ctx.Err() == nil && adapter != "" && len(runner) > 0 {
		if files, ok, _, canceled := runNodeListProbe(ctx, root, gitDir, runner, adapter, nil, baseEnv, deadline); ok && !canceled && len(files) > 0 {
			_ = storage.SaveImpactBaseline(
				storage.ImpactBaselinePath(gitDir),
				storage.ImpactBaselineRecord{
					Schema:           storage.ImpactBaselineSchema,
					Adapter:          adapter,
					Tree:             tree,
					Fingerprint:      fingerprint,
					FingerprintParts: reuseToStorageFingerprintParts(fpParts),
					VerifiedAt:       verifiedAt,
					TotalTestable:    len(files),
					TestFiles:        files,
				},
			)
		}
	}
	state := loadUnitCacheState(gitDir)
	reuse.UpsertFullPass(&state, tree, fingerprint, verifiedAt, maxEntries)
	state.LastFailedUnits = nil
	_ = storage.SaveUnitCache(storage.UnitCachePath(gitDir), reuseToStorageUnitCache(state))
}

func runNodeFullWithBaseline(ctx context.Context, root, gitDir string, cfg config.Config, plan testplan.Plan, initialTree, fingerprint string, fpParts reuse.FingerprintParts, adapter string, runner []string, fallbackReason string, saveBaseline bool, timeout time.Duration, deadline time.Time, invocations []invocation, options Options) Result {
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
		res := blockedWithTail(combined, fmt.Sprintf("run: `%s` exited %d.", strings.Join(plan.Argv, " "), exitCode), "fix the failure above, then re-run `dfs-cli run`.")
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
	nodeRunner := adapter
	if nodeRunner == "" {
		nodeRunner = runnerNameFor(engine.For(plan.Argv))
	}
	record, recFail := recordPassEvidenceWithGitDir(gitDir, root, combined, receipt.PassEvidence{
		TreeHash:     initialTree,
		Target:       "all",
		VerifiedAt:   nowUTC(),
		Source:       receipt.ProvenanceExecuted,
		Runner:       nodeRunner,
		Command:      plan.Argv,
		BaselineTree: initialTree,
	})
	if recFail != nil {
		return *recFail
	}
	if fingerprint != "" {
		saveNodeImpactBaselineAfterFull(ctx, root, gitDir, initialTree, fingerprint, fpParts, record.VerifiedAt, adapter, runner, maxFullEntriesForConfig(cfg), saveBaseline, options.baseEnv(), deadline)
	}
	recordOutputSNRFallback(root, options.Version, "node", combined)
	diagNote := checkUnmatchedDiffRunner(root, options.Version, "node", options.worktreeChanges)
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
		Runner:         nodeRunner,
		BaselineTree:   initialTree,
	}
}

func runNodeImpactAndCache(ctx context.Context, root string, cfg config.Config, plan testplan.Plan, initialTree string, timeout time.Duration, deadline time.Time, invocations []invocation, options Options) (Result, bool) {
	if ctx.Err() != nil {
		return contextInterruptedResult(ctx, timeout), true
	}
	gitDir, ok := options.resolvedGitDir(root)
	if !ok {
		return Result{}, false
	}
	adapter, scriptMatched, mismatch := resolveNodeImpactAdapter(root, cfg)
	if mismatch != "" {
		if cfg.Impact.Enabled {
			return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, "", nil, mismatch, false, timeout, deadline, invocations, options), true
		}
		return Result{}, false
	}
	if adapter == "" {
		return Result{}, false
	}
	// Check canonical command eligibility BEFORE cache lookup or writing FullEntries
	// so partial/custom/lifecycle-bypassing commands can never be cached as full passes.
	if eligible, reason := engine.NodeCommandAllowlisted(plan.Argv, adapter, scriptMatched); !eligible {
		if options.autoMode() && !cfg.Cache.Configured {
			return Result{}, false
		}
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, adapter, nil, reason, false, timeout, deadline, invocations, options), true
	}
	if options.autoMode() && !autoNodeAdapterReady(root, adapter) {
		return Result{}, false
	}
	runner, runnerVersion, runnerOK, runnerReason := resolveLocalNodeRunner(root, adapter)
	if !runnerOK {
		if cfg.Impact.IsReviewed() {
			return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, adapter, nil, runnerReason, false, timeout, deadline, invocations, options), true
		}
		return Result{}, false
	}
	probeStart := time.Now()
	fingerprint, fpParts, fpOK := nodeImpactFingerprint(ctx, root, initialTree, adapter, runnerVersion, cfg, plan.Argv, deadline)
	options.stats.addProbe(probeStart)
	if ctx.Err() != nil {
		return contextInterruptedResult(ctx, timeout), true
	}
	if !fpOK {
		if cfg.Impact.IsReviewed() {
			return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, "", reuse.FingerprintParts{}, adapter, runner, "cannot probe Node toolchain inputs", false, timeout, deadline, invocations, options), true
		}
		return Result{}, false
	}
	isCI := reuse.DisabledByCI(os.Environ())
	impactActive := cfg.Impact.IsReviewed() || options.autoMode()
	cacheState := loadUnitCacheState(gitDir)

	// Same-tree full LRU requires no pending failed units and no active always_run targets (#116).
	if !options.Fresh && !isCI && len(cacheState.LastFailedUnits) == 0 && (!impactActive || len(cfg.Impact.AlwaysRun) == 0) {
		if ts, hit := reuse.LookupFullPass(cacheState, initialTree, fingerprint); hit {
			currentTree, treeOK := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
			if !treeOK {
				return blockedWithTail("", "run: cannot compute the worktree tree hash.", "check that `git add -A` / `git write-tree` work in this repo."), true
			}
			if currentTree == initialTree {
				reuse.UpsertFullPass(&cacheState, initialTree, fingerprint, ts, maxFullEntriesForConfig(cfg))
				_ = storage.SaveUnitCache(storage.UnitCachePath(gitDir), reuseToStorageUnitCache(cacheState))
				nodeRunner := runnerNameFor(adapter)
				if _, failure := recordPassEvidenceWithGitDir(gitDir, root, "", receipt.PassEvidence{
					TreeHash:     initialTree,
					Target:       "all",
					VerifiedAt:   ts,
					Source:       receipt.ProvenanceReused,
					Runner:       nodeRunner,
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
					Runner:       nodeRunner,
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
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, reason, false, timeout, deadline, invocations, options), true
	}
	if options.Fresh {
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, "fresh run bypasses impact selection", true, timeout, deadline, invocations, options), true
	}
	if isCI {
		reason := "CI environment disables impact selection"
		if options.autoMode() {
			reason = ""
		}
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, reason, true, timeout, deadline, invocations, options), true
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
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, reason, true, timeout, deadline, invocations, options), true
	}
	if baseline.Adapter != adapter {
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, "impact baseline adapter changed", true, timeout, deadline, invocations, options), true
	}
	if baseline.Fingerprint != fingerprint {
		reason := reuse.DescribeFingerprintChange(storageToReuseFingerprintParts(baseline.FingerprintParts), fpParts, cfg.Cache.EnvKeysSet)
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, reason, true, timeout, deadline, invocations, options), true
	}
	rawChanges, diffOK := git.DiffTreeStatus(root, baseline.Tree, initialTree)
	if !diffOK {
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, "cannot diff impact baseline tree against worktree", true, timeout, deadline, invocations, options), true
	}
	if len(rawChanges) == 0 {
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, "no changed paths since baseline", true, timeout, deadline, invocations, options), true
	}
	changes := make([]testplan.TreeChange, len(rawChanges))
	changedFiles := make([]string, 0, len(rawChanges))
	for i, c := range rawChanges {
		changes[i] = testplan.TreeChange{Status: c.Status, Path: c.Path}
		status := strings.ToUpper(strings.TrimSpace(c.Status))
		if strings.HasPrefix(status, "D") {
			return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, "deleted file changed: "+c.Path, true, timeout, deadline, invocations, options), true
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, "renamed/copied file changed: "+c.Path, true, timeout, deadline, invocations, options), true
		}
		changedFiles = append(changedFiles, c.Path)
	}
	listStart := time.Now()
	related, relatedOK, relatedErr, canceled := runNodeListProbe(ctx, root, gitDir, runner, adapter, changedFiles, options.baseEnv(), deadline)
	options.stats.addProbe(listStart)
	if canceled {
		options.stats.setOutcome(storage.RunOutcomeCanceled)
		return blocked("run: canceled; no new receipt was issued.", "re-run `dfs-cli run` when ready."), true
	}
	selectStart := time.Now()
	decision := testplan.SelectNodeImpact(testplan.NodeImpactInput{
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
		AutoMode:         options.autoMode(),
	})
	options.stats.addSelect(selectStart)
	if decision.Fallback {
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, decision.FallbackReason, true, timeout, deadline, invocations, options), true
	}

	toRunIDs := make([]string, len(decision.Units))
	for i, u := range decision.Units {
		toRunIDs[i] = u.ID
		if adapter == "vitest" && hasVitestRegexMeta(u.ID) {
			return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, "vitest path contains regex metacharacters: "+u.ID, true, timeout, deadline, invocations, options), true
		}
	}

	tmpFile, err := os.CreateTemp(gitDir, nodeReportTempPattern)
	if err != nil {
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, "cannot create ephemeral JSON report file", true, timeout, deadline, invocations, options), true
	}
	reportPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(reportPath)

	argv := append([]string(nil), runner...)
	if adapter == "vitest" {
		argv = append(argv, "run", "--reporter=default", "--reporter=json", "--outputFile="+reportPath)
		argv = append(argv, toRunIDs...)
	} else {
		argv = append(argv, "--runTestsByPath")
		argv = append(argv, toRunIDs...)
		argv = append(argv, "--json", "--outputFile="+reportPath)
	}
	if argvByteLen(argv) > maxNodeArgvBytes {
		return runNodeFullWithBaseline(ctx, root, gitDir, cfg, plan, initialTree, fingerprint, fpParts, adapter, runner, "impact run command exceeds 16 KiB argv limit", true, timeout, deadline, invocations, options), true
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
	options.stats.setStrategy(storage.RunStrategyImpactExecuted)
	options.stats.setUnits(len(toRunIDs), len(toRunIDs), 0, decision.TotalTestable)
	proc, startErr := timedProcessRun(ctx, options.stats, withHeartbeat(process.Request{
		Argv: argv, Dir: root, Env: engine.SpawnEnv(root, argv, options.baseEnv()), Timeout: reqTimeout,
	}, options, argv), false)
	if startErr != nil {
		invErr := persistFailureCache(gitDir, initialTree, toRunIDs)
		return appendCacheInvalidationErr(blocked("run: could not start "+adapter+" — "+startErr.Error(), "check your local Node test runner and re-run `dfs-cli run`."), invErr), true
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
		failedIDs := failedNodeFilesFromReport(root, reportPath, toRunIDs)
		invErr := persistFailureCache(gitDir, initialTree, failedIDs)
		return appendCacheInvalidationErr(blockedWithTail(tail, fmt.Sprintf("run: impact test failed in %s (exit %d).", strings.Join(failedIDs, ", "), proc.ExitCode),
			"fix the failure above, then re-run `dfs-cli run`."), invErr), true
	}

	rawReport, reportOK := readBoundedReport(reportPath)
	if !reportOK {
		invErr := persistFailureCache(gitDir, initialTree, toRunIDs)
		return appendCacheInvalidationErr(blockedWithTail(tail, "run: zero test cases executed — missing or unreadable Node JSON report (#104).",
			"ensure the configured Vitest/Jest runner writes --outputFile JSON reports."), invErr), true
	}
	ev, parseOK := engine.ParseNodeJSONReport(rawReport)
	if !parseOK || !ev.Success || ev.TotalPassed <= 0 {
		invErr := persistFailureCache(gitDir, initialTree, toRunIDs)
		return appendCacheInvalidationErr(blockedWithTail(tail, "run: zero test cases executed — invalid or empty Node JSON report (#104).",
			"add real tests and verify the JSON reporter emits positive pass counts."), invErr), true
	}
	normFiles := mergeNormalizedNodeFiles(root, ev.Files)
	passedSet := make(map[string]bool, len(toRunIDs))
	for _, id := range toRunIDs {
		f, exists := normFiles[id]
		if !exists || !f.OK || f.Failed > 0 || f.Passed <= 0 {
			invErr := persistFailureCache(gitDir, initialTree, []string{id})
			return appendCacheInvalidationErr(blockedWithTail(tail, fmt.Sprintf("run: zero test cases executed in selected test file %s (#104).", id),
				"add real tests or remove the empty file from impact triggers/always_run."), invErr), true
		}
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

	scopeLabel := fmt.Sprintf("impact:%d/%d", len(decision.Units), decision.TotalTestable)
	summary := &receipt.ImpactSummary{
		Ran:      len(toRunIDs),
		Reused:   0,
		Total:    decision.TotalTestable,
		Units:    toRunIDs,
		Triggers: decision.MatchedTriggers,
	}
	verifiedAt := nowUTC()
	nodeRunner := runnerNameFor(adapter)
	if _, failure := recordPassEvidenceWithGitDir(gitDir, root, tail, receipt.PassEvidence{
		TreeHash:      initialTree,
		Target:        scopeLabel,
		VerifiedAt:    verifiedAt,
		Source:        receipt.ProvenanceExecuted,
		Runner:        nodeRunner,
		Command:       plan.Argv,
		BaselineTree:  baseline.Tree,
		ImpactSummary: summary,
	}); failure != nil {
		return *failure, true
	}
	clearPassedFromLastFailed(&cacheState, passedSet)
	_ = storage.SaveUnitCache(storage.UnitCachePath(gitDir), reuseToStorageUnitCache(cacheState))

	return Result{
		ExitCode:      0,
		Kind:          KindVerified,
		Tail:          tail,
		Scope:         scopeLabel,
		TreeHash:      initialTree,
		Source:        receipt.ProvenanceExecuted,
		Runner:        nodeRunner,
		BaselineTree:  baseline.Tree,
		ImpactSummary: summary,
	}, true
}
