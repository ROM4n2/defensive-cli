package run

import (
	"fmt"
	"os"

	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/receipt"
	"github.com/ROM4n2/defensive-cli/internal/storage"
)

// invalidateAttempt is idempotent: keep different-tree evidence and the
// independent acceptance proof unless this exact acceptance command failed.
// If any retirement cannot be persisted the pending marker stays in place.
func invalidateAttempt(gitDir string, attempt storage.Attempt) error {
	// Keep historical tree evidence, but a later docs-only or scoped run
	// must not derive a new receipt from it after an observed failure.
	if attempt.AcceptanceKey == "" {
		if err := storage.MarkScopeBaselineInvalidated(gitDir); err != nil {
			return err
		}
	}
	statePath := storage.StatePath(gitDir)
	previous, err := storage.ReadState(statePath)
	if err != nil {
		return err
	}
	next := previous
	if previous.TreeHash == attempt.Tree && (attempt.AcceptanceKey == "" || previous.Target == "acceptance") {
		next.TreeHash = ""
		next.Target = ""
		next.VerifiedAt = ""
	}
	if attempt.AcceptanceKey != "" && previous.AcceptanceKey == attempt.AcceptanceKey {
		next.AcceptanceKey = ""
	}
	if next != previous {
		if err := storage.Save(statePath, next); err != nil {
			return err
		}
	}
	// A later cache hit must not restore a receipt retired by a real failure.
	// Unreadable cache contents cannot prove they belong to another tree.
	cachePath := storage.LastPassPath(gitDir)
	if cached, ok := storage.LoadLastPass(cachePath); attempt.AcceptanceKey == "" && (!ok || cached.Tree == attempt.Tree) {
		if err := discardUnknownFile(cachePath); err != nil {
			return err
		}
	}
	if !attempt.KeepProgress {
		progressPath := storage.ProgressPath(gitDir)
		if progress, ok := storage.LoadProgress(progressPath); !ok || progress.TreeHash == attempt.Tree {
			if err := discardUnknownFile(progressPath); err != nil {
				return err
			}
		}
	}
	if attempt.AcceptanceKey == "" {
		unitCachePath := storage.UnitCachePath(gitDir)
		if _, statErr := os.Lstat(unitCachePath); statErr == nil {
			uc, ok := storage.LoadUnitCache(unitCachePath)
			if !ok {
				if err := discardUnknownFile(unitCachePath); err != nil {
					return err
				}
			} else if len(uc.FullEntries) > 0 {
				kept := make([]storage.FullPassRecord, 0, len(uc.FullEntries))
				for _, entry := range uc.FullEntries {
					if entry.Tree != attempt.Tree {
						kept = append(kept, entry)
					}
				}
				if len(kept) != len(uc.FullEntries) {
					uc.FullEntries = kept
					if err := storage.SaveUnitCache(unitCachePath, uc); err != nil {
						return err
					}
				}
			}
		}
	}
	return storage.ClearAttempt(gitDir)
}

func discardUnknownFile(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("cannot retire non-regular evidence file %s", path)
	}
	err = os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func recoverAttempt(gitDir string) error {
	attempt, err := storage.ReadAttempt(gitDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return invalidateAttempt(gitDir, attempt)
}

func finishAttempt(gitDir string, attempt storage.Attempt, result *Result) {
	var err error
	if result.ExitCode != 0 && !result.preservePriorProof {
		err = invalidateAttempt(gitDir, attempt)
	} else {
		// Only an ordinary verified full suite may establish a new scope
		// baseline. A cache hit, partial or independent acceptance cannot.
		if result.ExitCode == 0 && result.Kind == KindVerified && result.Scope == "all" &&
			attempt.AcceptanceKey == "" && (result.Source == "" || result.Source == receipt.ProvenanceExecuted) {
			err = discardUnknownFile(storage.ScopeInvalidatedPath(gitDir))
		}
		if err == nil {
			err = storage.ClearAttempt(gitDir)
		}
	}
	if err != nil {
		// A result whose journal cannot be settled is not a verification;
		// Stop will reject the pending marker even if old evidence survived.
		if result.ExitCode != 0 {
			result.Reason += " Receipt invalidation incomplete: " + err.Error() + "."
			result.Action = "check permissions on the Git directory, then re-run `dfs-cli run`."
		} else {
			*result = blockedWithTail(result.Tail, "run: could not settle the receipt — "+err.Error(),
				"check permissions on the Git directory, then re-run `dfs-cli run`.")
		}
	}
}

// A successful execution whose input changed does not contradict the historical
// proof of the old tree. Keep that proof, but never sign the new tree.
func changedTreeResult(tail, reason, action string) Result {
	result := blockedWithTail(tail, reason, action)
	result.preservePriorProof = true
	return result
}

func lockRunReceipt(root string) (string, *os.File, *Result) {
	gitDir, ok := git.Dir(root)
	if !ok {
		result := blocked("run: cannot resolve the git directory.", "run this from inside a Git repository.")
		return "", nil, &result
	}
	lock, err := storage.LockReceipt(gitDir)
	if err != nil {
		result := blocked("run: receipt transaction unavailable — "+err.Error(), "wait for the existing run/check or fix Git directory permissions, then re-run `dfs-cli run`.")
		return "", nil, &result
	}
	if err := recoverAttempt(gitDir); err != nil {
		_ = lock.Close()
		result := blocked("run: could not recover pending receipt — "+err.Error(), "check permissions and pending evidence in the Git directory, then re-run `dfs-cli run`.")
		return "", nil, &result
	}
	return gitDir, lock, nil
}

func beginAttempt(gitDir, tree string, argv []string, acceptance bool) (storage.Attempt, *Result) {
	attempt := storage.Attempt{Tree: tree, KeepProgress: acceptance}
	if acceptance {
		attempt.AcceptanceKey = receipt.AcceptanceKey(tree, argv)
	}
	if err := storage.SaveAttempt(gitDir, attempt); err != nil {
		result := blocked("run: could not begin receipt transaction — "+err.Error(), "check permissions on the Git directory, then re-run `dfs-cli run`.")
		return storage.Attempt{}, &result
	}
	return attempt, nil
}

// Preserve partial shard progress only once the actual resume path is chosen.
// Scope planning and cache reuse precede resume, so configuration eligibility
// alone does not establish that this attempt's progress can be trusted.
func markResumeAttempt(gitDir string, attempt *storage.Attempt) *Result {
	next := *attempt
	next.KeepProgress = true
	if err := storage.SaveAttempt(gitDir, next); err != nil {
		result := blocked("run: could not begin resume receipt transaction — "+err.Error(), "check permissions on the Git directory, then re-run `dfs-cli run`.")
		return &result
	}
	*attempt = next
	return nil
}

func recordPass(root, tree, target, accepted, tail, verifiedAt string) (storage.Record, *Result) {
	return recordPassWithProvenance(root, tree, target, accepted, tail, verifiedAt, "", "", nil)
}

func recordPassWithProvenance(root, tree, target, accepted, tail, verifiedAt, source, baselineTree string, summary *receipt.ImpactSummary) (storage.Record, *Result) {
	gitDir, ok := git.Dir(root)
	if !ok {
		result := blockedWithTail(tail, "run: cannot resolve the git directory.", "run this from inside a Git repository.")
		return storage.Record{}, &result
	}
	statePath := storage.StatePath(gitDir)
	previous, err := storage.ReadState(statePath)
	if err != nil {
		result := blockedWithTail(tail, "run: could not save the receipt — could not load prior state: "+err.Error(),
			"check permissions on the Git directory, then re-run `dfs-cli run`.")
		return storage.Record{}, &result
	}
	proof := receipt.NewPassWithProvenance(tree, target, verifiedAt, accepted, previous.AcceptanceKey, source, baselineTree, summary)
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
	record := storage.Record{
		TreeHash: proof.TreeHash, Target: proof.Target, VerifiedAt: proof.VerifiedAt,
		FailCount: proof.FailCount, AcceptanceKey: proof.AcceptanceKey,
		Source: proof.Source, BaselineTree: proof.BaselineTree, ImpactSummary: wireSummary,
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
