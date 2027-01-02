package run

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

type goImpactUnit struct {
	unit testplan.SelectedUnit
	hash string
}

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
		TreeHash:       initialTree,
		Target:         "all",
		VerifiedAt:     nowUTC(),
		Source:         receipt.ProvenanceExecuted,
		Runner:         "go",
		Command:        plan.Argv,
		BaselineTree:   initialTree,
		SkippedModules: options.skippedModules,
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
		SkippedModules: options.skippedModules,
	}
}

func buildGoImpactGroupInvocations(toRun []goImpactUnit) ([]string, map[string][]string, []invocation) {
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
	return toRunIDs, grouped, groupInvocations
}

func executeGoImpactGroups(ctx context.Context, root, gitDir, initialTree string, timeout time.Duration, deadline time.Time, groupInvocations []invocation, toRunIDs []string, options Options) ([]process.Result, *Result) {
	results := make([]process.Result, 0, len(groupInvocations))
	for _, ginv := range groupInvocations {
		reqTimeout := time.Duration(0)
		if timeout > 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				err := persistFailureCache(gitDir, initialTree, toRunIDs)
				res := appendCacheInvalidationErr(timeoutBlocked(combineResults(results, groupInvocations), timeout, nil), err)
				return nil, &res
			}
			reqTimeout = remaining
		}
		env := engine.SpawnEnv(root, ginv.Argv, options.baseEnv())
		proc, startErr := timedProcessRun(ctx, options.stats, withHeartbeat(process.Request{
			Argv: ginv.Argv, Dir: root, Env: env, Timeout: reqTimeout,
		}, options, ginv.Argv), false)
		if startErr != nil {
			err := persistFailureCache(gitDir, initialTree, toRunIDs)
			res := appendCacheInvalidationErr(blocked("run: could not start go test — "+startErr.Error(), "check your Go toolchain and re-run `dfs-cli run`."), err)
			return nil, &res
		}
		if proc.Outcome == process.OutcomeTimedOut {
			recordCleanupIncomplete(root, options.Version, proc.CleanupError)
			err := persistFailureCache(gitDir, initialTree, toRunIDs)
			res := appendCacheInvalidationErr(timeoutBlocked(combineResults(append(results, proc), groupInvocations), timeout, proc.CleanupError), err)
			return nil, &res
		}
		if proc.Outcome == process.OutcomeCanceled {
			err := persistFailureCache(gitDir, initialTree, toRunIDs)
			reason := "run: canceled; no new receipt was issued."
			if proc.CleanupError != nil {
				recordCleanupIncomplete(root, options.Version, proc.CleanupError)
				reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
			}
			res := appendCacheInvalidationErr(blockedWithTail(combineResults(append(results, proc), groupInvocations), reason, "re-run `dfs-cli run` when ready."), err)
			return nil, &res
		}
		if proc.CleanupError != nil {
			recordCleanupIncomplete(root, options.Version, proc.CleanupError)
			err := persistFailureCache(gitDir, initialTree, toRunIDs)
			res := appendCacheInvalidationErr(blockedWithTail(combineResults(append(results, proc), groupInvocations), "run: process-tree cleanup incomplete — "+proc.CleanupError.Error()+".",
				"check for leftover test processes, then re-run `dfs-cli run`."), err)
			return nil, &res
		}
		results = append(results, proc)
	}
	return results, nil
}

func validateAndRecordGoImpactPass(root, gitDir string, plan testplan.Plan, initialTree, baselineTree, fingerprint, scopeLabel string, summary *receipt.ImpactSummary, toRun []goImpactUnit, toRunIDs, reusedIDs []string, grouped map[string][]string, groupInvocations []invocation, results []process.Result, cacheState *reuse.UnitCacheState, options Options) Result {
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
			"fix the failure above, then re-run `dfs-cli run`."), err)
	}
	pkgEv := make(map[string]engine.GoPackageEvidence)
	for _, proc := range results {
		groupEv, streamOK := engine.NativeGoPackageEvidence(proc.Stdout)
		if !streamOK {
			err := persistFailureCache(gitDir, initialTree, toRunIDs)
			return appendCacheInvalidationErr(blockedWithTail(tail, fmt.Sprintf("run: zero test cases executed — %s.", engine.NoCompleteGoEvidenceReason),
				"ensure selected packages emit native go test -json events."), err)
		}
		for id, ev := range groupEv {
			if _, dup := pkgEv[id]; dup {
				err := persistFailureCache(gitDir, initialTree, toRunIDs)
				return appendCacheInvalidationErr(blockedWithTail(tail, fmt.Sprintf("run: duplicate native test evidence for package %s.", id),
					"ensure import paths are unique across modules."), err)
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
				"add real tests or remove the empty package from impact triggers/always_run."), err)
		}
		passedSet[p.unit.ID] = true
		if p.unit.Cacheable {
			newProofs[p.unit.ID] = reuse.UnitProof{
				BaselineTree: baselineTree,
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
			"check that `git add -A` / `git write-tree` work in this repo.")
	}
	if finalTree != initialTree {
		return changedTreeResult(tail, "run: worktree changed while tests were running; no new receipt was issued.",
			"stop concurrent edits or tracked output writes, then re-run `dfs-cli run`.")
	}

	source := receipt.ProvenanceExecuted
	if len(reusedIDs) > 0 {
		source = receipt.ProvenanceMixed
	}
	if _, failure := recordPassEvidenceWithGitDir(gitDir, root, tail, receipt.PassEvidence{
		TreeHash:       initialTree,
		Target:         scopeLabel,
		VerifiedAt:     verifiedAt,
		Source:         source,
		Runner:         "go",
		Command:        plan.Argv,
		BaselineTree:   baselineTree,
		ImpactSummary:  summary,
		SkippedModules: options.skippedModules,
	}); failure != nil {
		return *failure
	}
	reuse.RecordUnitPasses(cacheState, newProofs)
	clearPassedFromLastFailed(cacheState, passedSet)
	_ = storage.SaveUnitCache(storage.UnitCachePath(gitDir), reuseToStorageUnitCache(*cacheState))

	return Result{
		ExitCode:       0,
		Kind:           KindVerified,
		Tail:           tail,
		Scope:          scopeLabel,
		TreeHash:       initialTree,
		Source:         source,
		Runner:         "go",
		BaselineTree:   baselineTree,
		ImpactSummary:  summary,
		SkippedModules: options.skippedModules,
	}
}
