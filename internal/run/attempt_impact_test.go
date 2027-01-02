package run

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func seedAttemptImpactEvidence(t *testing.T, dir, baselineTree string) (storage.UnitCacheRecord, storage.ImpactBaselineRecord) {
	t.Helper()
	const stamp = "2026-12-24T00:00:00+00:00"
	cache := storage.UnitCacheRecord{
		Schema: storage.UnitCacheSchema,
		FullEntries: []storage.FullPassRecord{
			{Tree: "matching", Fingerprint: "fp", VerifiedAt: stamp},
			{Tree: "other", Fingerprint: "fp", VerifiedAt: stamp},
		},
		UnitProofs: map[string]storage.UnitProofRecord{
			"pkg/a": {BaselineTree: baselineTree, Fingerprint: "fp", UnitHash: "prior", PassedCount: 1, VerifiedAt: stamp},
		},
		LastFailedUnits: []string{"pkg/b"},
	}
	baseline := storage.ImpactBaselineRecord{
		Schema: storage.ImpactBaselineSchema, Tree: baselineTree, Fingerprint: "fp", VerifiedAt: stamp,
		Nodes: map[string]storage.BaselineGraphNode{"pkg/a": {ImportPath: "pkg/a", Dir: "a", HasTests: true}},
	}
	if err := storage.SaveUnitCache(storage.UnitCachePath(dir), cache); err != nil {
		t.Fatal(err)
	}
	if err := storage.SaveImpactBaseline(storage.ImpactBaselinePath(dir), baseline); err != nil {
		t.Fatal(err)
	}
	return cache, baseline
}

func TestAttemptRecoveryRetiresUnscopedImpactEvidence(t *testing.T) {
	runTestParallel(t)
	for _, baselineTree := range []string{"matching", "other"} {
		t.Run(baselineTree, func(t *testing.T) {
			dir := t.TempDir()
			cache, _ := seedAttemptImpactEvidence(t, dir, baselineTree)
			if err := storage.SaveAttempt(dir, storage.Attempt{Tree: "matching"}); err != nil {
				t.Fatal(err)
			}
			if err := recoverAttempt(dir); err != nil {
				t.Fatal(err)
			}
			got, ok := storage.LoadUnitCache(storage.UnitCachePath(dir))
			if !ok || !reflect.DeepEqual(got.FullEntries, cache.FullEntries[1:]) ||
				len(got.UnitProofs) != 0 || !reflect.DeepEqual(got.LastFailedUnits, cache.LastFailedUnits) {
				t.Fatalf("recovery retained uncertain proof or lost unrelated evidence: %+v, ok=%v", got, ok)
			}
			if _, err := os.Lstat(storage.ImpactBaselinePath(dir)); !os.IsNotExist(err) {
				t.Fatalf("uncertain baseline must force a true full run: %v", err)
			}
			if _, err := storage.ReadAttempt(dir); !os.IsNotExist(err) {
				t.Fatalf("settled pending intent: %v", err)
			}
		})
	}
}

func TestAcceptanceAttemptRecoveryKeepsOrdinaryImpactEvidence(t *testing.T) {
	runTestParallel(t)
	dir := t.TempDir()
	cache, baseline := seedAttemptImpactEvidence(t, dir, "other")
	if err := storage.SaveAttempt(dir, storage.Attempt{Tree: "matching", AcceptanceKey: "acceptance", KeepProgress: true}); err != nil {
		t.Fatal(err)
	}
	if err := recoverAttempt(dir); err != nil {
		t.Fatal(err)
	}
	gotCache, ok := storage.LoadUnitCache(storage.UnitCachePath(dir))
	if !ok || !reflect.DeepEqual(gotCache, cache) {
		t.Fatalf("acceptance recovery retired independent ordinary cache: %+v", gotCache)
	}
	gotBaseline, ok := storage.LoadImpactBaseline(storage.ImpactBaselinePath(dir))
	if !ok || !reflect.DeepEqual(gotBaseline, baseline) {
		t.Fatalf("acceptance recovery retired independent ordinary baseline: %+v", gotBaseline)
	}
}

func TestAttemptRecoveryCannotSettleUnretirableImpactEvidence(t *testing.T) {
	runTestParallel(t)
	for _, name := range []string{storage.UnitCacheFileName, storage.ImpactBaselineFileName} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			attempt := storage.Attempt{Tree: "matching"}
			if err := storage.SaveAttempt(dir, attempt); err != nil {
				t.Fatal(err)
			}
			if err := recoverAttempt(dir); err == nil {
				t.Fatal("settled despite being unable to retire non-regular evidence")
			}
			if got, err := storage.ReadAttempt(dir); err != nil || got != attempt {
				t.Fatalf("pending marker must survive retirement failure: %+v %v", got, err)
			}
			if err := storage.RequireSettled(dir); err == nil {
				t.Fatal("Stop would allow unsettled evidence")
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := recoverAttempt(dir); err != nil {
				t.Fatal(err)
			}
			if err := storage.RequireSettled(dir); err != nil {
				t.Fatalf("corrected recovery should settle: %v", err)
			}
		})
	}
}
