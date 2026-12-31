package run

import (
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

// seedScopedAllReceipt arranges the previous verification as a fixture; it
// does not verify the repository. Tests using it still execute the selected
// or fallback command, compute real Git snapshots and observe the actual receipt.
// Keep full-run baselines in the receipt lifecycle, committed-change regression,
// and chained-scope tests so a synthetic receipt cannot mask a signing defect.
func seedScopedAllReceipt(t *testing.T, repo string) {
	t.Helper()
	tree, ok := git.WorktreeTreeHash(repo)
	if !ok || tree == "" {
		t.Fatal("cannot compute baseline tree hash")
	}
	scopedSaveReceipt(t, repo, storage.Record{
		TreeHash: tree, Target: "all", VerifiedAt: "2026-12-24T00:00:00Z",
	})
}
