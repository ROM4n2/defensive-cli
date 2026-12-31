package run

import (
	"fmt"
	"os"

	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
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
	changed := false
	if previous.TreeHash == attempt.Tree && (attempt.AcceptanceKey == "" || previous.Target == "acceptance") {
		next.TreeHash = ""
		next.Target = ""
		next.VerifiedAt = ""
		next.Source = ""
		next.Runner = ""
		next.Command = nil
		next.BaselineTree = ""
		next.ImpactSummary = nil
		changed = true
	}
	if attempt.AcceptanceKey != "" && previous.AcceptanceKey == attempt.AcceptanceKey {
		next.AcceptanceKey = ""
		changed = true
	}
	if changed {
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
		if err := invalidateAttemptImpactEvidence(gitDir, attempt.Tree); err != nil {
			return err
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

func lockRunReceipt(root string, targeted bool) (string, *os.File, *Result) {
	return lockRunReceiptWithGitDir(root, "", targeted)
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

func runnerNameFor(engineName string) string {
	if engineName == "" {
		return "custom"
	}
	return engineName
}

// recordPassEvidence is the single receipt writer for every verified path.
// It fails closed if required provenance (Source, Runner, Command) is missing.
func recordPassEvidence(root, tail string, ev receipt.PassEvidence) (storage.Record, *Result) {
	return recordPassEvidenceWithGitDir("", root, tail, ev)
}
