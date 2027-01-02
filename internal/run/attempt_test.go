package run

import (
	"os"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestAttemptRecoveryRetiresOnlyMatchingEvidence(t *testing.T) {
	runTestParallel(t)
	dir := t.TempDir()
	state := storage.Record{TreeHash: "matching", Target: "all", VerifiedAt: "stamp", FailCount: 2, AcceptanceKey: "independent"}
	oldCache := storage.LastPassRecord{Tree: "other", VerifiedAt: "old"}
	progress := storage.ProgressRecord{TreeHash: "matching", Completed: []string{"suite"}, Evidence: map[string]int{"suite": 1}}
	if err := storage.Save(storage.StatePath(dir), state); err != nil {
		t.Fatal(err)
	}
	if err := storage.SaveLastPass(storage.LastPassPath(dir), oldCache); err != nil {
		t.Fatal(err)
	}
	if err := storage.SaveProgress(storage.ProgressPath(dir), progress); err != nil {
		t.Fatal(err)
	}
	attempt := storage.Attempt{Tree: "matching", KeepProgress: true}
	if err := storage.SaveAttempt(dir, attempt); err != nil {
		t.Fatal(err)
	}
	if err := recoverAttempt(dir); err != nil {
		t.Fatal(err)
	}
	got := storage.Load(storage.StatePath(dir))
	if got.TreeHash != "" || got.Target != "" || got.VerifiedAt != "" || got.FailCount != 2 || got.AcceptanceKey != "independent" {
		t.Fatalf("retired receipt: %+v", got)
	}
	if got, ok := storage.LoadLastPass(storage.LastPassPath(dir)); !ok || got != oldCache {
		t.Fatalf("other-tree cache changed: %+v", got)
	}
	if got, ok := storage.LoadProgress(storage.ProgressPath(dir)); !ok || got.Evidence["suite"] != 1 {
		t.Fatalf("resume evidence lost: %+v", got)
	}
	if _, err := storage.ReadAttempt(dir); !os.IsNotExist(err) {
		t.Fatalf("pending intent not cleared: %v", err)
	}

	// A failed non-resumable (including targeted) attempt must retire a cache
	// and progress of its own tree, not let another full run silently reuse it.
	oldCache.Tree = "matching"
	if err := storage.SaveLastPass(storage.LastPassPath(dir), oldCache); err != nil {
		t.Fatal(err)
	}
	if err := storage.SaveAttempt(dir, storage.Attempt{Tree: "matching"}); err != nil {
		t.Fatal(err)
	}
	if err := recoverAttempt(dir); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{storage.LastPassPath(dir), storage.ProgressPath(dir)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("stale evidence remained %s: %v", path, err)
		}
	}
}

func TestAttemptRecoveryRetiresMatchingFullEntryInUnitCache(t *testing.T) {
	runTestParallel(t)
	dir := t.TempDir()
	ucPath := storage.UnitCachePath(dir)
	if err := storage.SaveUnitCache(ucPath, storage.UnitCacheRecord{
		Schema: storage.UnitCacheSchema,
		FullEntries: []storage.FullPassRecord{
			{Tree: "matching", Fingerprint: "fp", VerifiedAt: "2026-12-24T00:00:00+00:00"},
			{Tree: "other", Fingerprint: "fp", VerifiedAt: "2026-12-24T00:00:00+00:00"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.SaveAttempt(dir, storage.Attempt{Tree: "matching"}); err != nil {
		t.Fatal(err)
	}
	if err := recoverAttempt(dir); err != nil {
		t.Fatal(err)
	}
	uc, ok := storage.LoadUnitCache(ucPath)
	if !ok || len(uc.FullEntries) != 1 || uc.FullEntries[0].Tree != "other" {
		t.Fatalf("expected only 'other' full entry retained, got ok=%v uc=%+v", ok, uc)
	}
}

func TestRecordPassEvidenceRejectsIncompleteProvenance(t *testing.T) {
	runTestParallel(t)
	cases := []struct {
		name string
		ev   receipt.PassEvidence
	}{
		{"missing source", receipt.PassEvidence{TreeHash: "t", Target: "all", Runner: "go", Command: []string{"go", "test"}}},
		{"missing runner", receipt.PassEvidence{TreeHash: "t", Target: "all", Source: receipt.ProvenanceExecuted, Command: []string{"go", "test"}}},
		{"missing command", receipt.PassEvidence{TreeHash: "t", Target: "all", Source: receipt.ProvenanceExecuted, Runner: "go"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, fail := recordPassEvidence(t.TempDir(), "", tc.ev)
			if fail == nil || fail.ExitCode != 1 || !strings.Contains(fail.Reason, "provenance incomplete") {
				t.Fatalf("expected incomplete provenance block, got %+v", fail)
			}
		})
	}
}
