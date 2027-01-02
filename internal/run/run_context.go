package run

import (
	"os"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func (o Options) resolvedGitDir(root string) (string, bool) {
	if o.repoCtx.GitDir != "" {
		return o.repoCtx.GitDir, true
	}
	return git.Dir(root)
}

func timedWorktreeTreeHashWithSession(stats *runStatsCollector, root string, session *git.WorktreeSnapshotSession) (string, bool) {
	start := time.Now()
	var hash string
	var ok bool
	if session != nil {
		hash, ok = session.TreeHash()
	} else {
		hash, ok = git.WorktreeTreeHash(root)
	}
	stats.addGitHash(start)
	return hash, ok
}

func lockRunReceiptWithGitDir(root, gitDir string, targeted bool) (string, *os.File, *Result) {
	if gitDir == "" {
		var ok bool
		gitDir, ok = git.Dir(root)
		if !ok {
			result := blocked("run: cannot resolve the git directory.", "run this from inside a Git repository.")
			return "", nil, &result
		}
	}
	lock, err := storage.LockReceipt(gitDir)
	if err != nil {
		action := "wait for the existing run/check or fix Git directory permissions, then re-run `dfs-cli run`."
		if targeted {
			action = "wait for the existing run/check (dfs-cli serializes per-worktree receipt/failure invalidation), or run your native test command directly / use a separate worktree for parallel checks."
		}
		result := blocked("run: receipt transaction unavailable — "+err.Error(), action)
		return "", nil, &result
	}
	if err := recoverAttempt(gitDir); err != nil {
		_ = lock.Close()
		result := blocked("run: could not recover pending receipt — "+err.Error(), "check permissions and pending evidence in the Git directory, then re-run `dfs-cli run`.")
		return "", nil, &result
	}
	return gitDir, lock, nil
}

// recordPassEvidenceWithGitDir avoids spawning `git rev-parse --git-dir` when
// the caller already resolved the repository context.
func recordPassEvidenceWithGitDir(gitDir, root, tail string, ev receipt.PassEvidence) (storage.Record, *Result) {
	if ev.Source == "" || ev.Runner == "" || len(ev.Command) == 0 {
		result := blockedWithTail(
			tail,
			"run: internal error — receipt provenance incomplete (source, runner, and command are required).",
			"re-run `dfs-cli run`.",
		)
		return storage.Record{}, &result
	}
	if gitDir == "" {
		var ok bool
		gitDir, ok = git.Dir(root)
		if !ok {
			result := blockedWithTail(tail, "run: cannot resolve the git directory.", "run this from inside a Git repository.")
			return storage.Record{}, &result
		}
	}
	statePath := storage.StatePath(gitDir)
	previous, err := storage.ReadState(statePath)
	if err != nil {
		result := blockedWithTail(tail, "run: could not save the receipt — could not load prior state: "+err.Error(),
			"check permissions on the Git directory, then re-run `dfs-cli run`.")
		return storage.Record{}, &result
	}
	ev.PreviousAcceptance = previous.AcceptanceKey
	proof := receipt.NewPassFromEvidence(ev)
	var wireSummary *storage.ImpactSummary
	if proof.ImpactSummary != nil {
		wireSummary = &storage.ImpactSummary{
			Ran:      proof.ImpactSummary.Ran,
			Reused:   proof.ImpactSummary.Reused,
			Total:    proof.ImpactSummary.Total,
			Units:    proof.ImpactSummary.Units,
			Triggers: proof.ImpactSummary.Triggers,
		}
	}
	var wireSkipped []storage.SkippedModule
	if len(proof.SkippedModules) > 0 {
		wireSkipped = make([]storage.SkippedModule, len(proof.SkippedModules))
		for i, mod := range proof.SkippedModules {
			wireSkipped[i] = storage.SkippedModule{Path: mod.Path, Reason: mod.Reason}
		}
	}
	record := storage.Record{
		TreeHash: proof.TreeHash, Target: proof.Target, VerifiedAt: proof.VerifiedAt,
		FailCount: proof.FailCount, AcceptanceKey: proof.AcceptanceKey,
		Source: proof.Source, Runner: proof.Runner, Command: proof.Command,
		BaselineTree: proof.BaselineTree, ImpactSummary: wireSummary,
		SkippedModules: wireSkipped,
	}
	if saveErr := storage.Save(statePath, record); saveErr != nil {
		result := blockedWithTail(
			tail,
			"run: could not save the receipt — "+saveErr.Error(),
			"check permissions on the Git directory, then re-run `dfs-cli run`.",
		)
		return storage.Record{}, &result
	}
	return record, nil
}

// impactFingerprintWithSession mirrors impactFingerprint while threading the
// Run()-scoped snapshot session into probeGoInputsWithSession without editing
// internal/run/impact_cache.go (owned by PR-4 in parallel).
func impactFingerprintWithSession(root string, cfg config.Config, invocations []invocation, deadline time.Time, session *git.WorktreeSnapshotSession) (string, reuse.FingerprintParts, bool) {
	candidates := make([]reuse.Candidate, 0, len(invocations))
	for _, inv := range invocations {
		candidates = append(candidates, reuse.Candidate{Argv: inv.Argv, Label: inv.Label})
	}
	probeEnd := time.Now().Add(3 * time.Second)
	if !deadline.IsZero() && deadline.Before(probeEnd) {
		probeEnd = deadline
	}
	tools, ok := probeGoInputsWithSession(root, invocations, probeEnd, session)
	if !ok {
		return "", reuse.FingerprintParts{}, false
	}
	fp, parts := reuse.GoFingerprintWithOptions(candidates, tools, os.Environ(), envPolicyOptions(cfg))
	return fp, parts, fp != ""
}
