package reuse

import (
	"reflect"
	"testing"
)

func TestFullPassLRUAndHit(t *testing.T) {
	var state UnitCacheState
	ts := "2026-12-24T10:00:00+00:00"
	UpsertFullPass(&state, "t1", "fp", ts, 2)
	UpsertFullPass(&state, "t2", "fp", ts, 2)
	if got, ok := LookupFullPass(state, "t1", "fp"); !ok || got != ts {
		t.Fatalf("expected hit on t1, got %q %v", got, ok)
	}
	// Touch t1 so t2 becomes oldest, then insert t3 -> evicts t2.
	UpsertFullPass(&state, "t1", "fp", ts, 2)
	UpsertFullPass(&state, "t3", "fp", ts, 2)
	if _, ok := LookupFullPass(state, "t2", "fp"); ok {
		t.Fatalf("expected t2 evicted, entries=%+v", state.FullEntries)
	}
	if _, ok := LookupFullPass(state, "t1", "fp"); !ok {
		t.Fatalf("expected t1 retained, entries=%+v", state.FullEntries)
	}
	if _, ok := LookupFullPass(state, "t3", "fp"); !ok {
		t.Fatalf("expected t3 retained, entries=%+v", state.FullEntries)
	}
}

func TestUnitCacheLookupValidationAndInvalidation(t *testing.T) {
	ts := "2026-12-24T10:00:00+00:00"
	hashA := ComputeUnitHash("x/a", []string{"go", "test", "-count=1", "x/a"}, map[string]string{"a/a.go": "111"})
	hashA2 := ComputeUnitHash("x/a", []string{"go", "test", "-count=1", "x/a"}, map[string]string{"a/a.go": "222"})
	if hashA == hashA2 {
		t.Fatal("file blob hash change must change unit hash")
	}

	var state UnitCacheState
	RecordUnitPasses(&state, map[string]UnitProof{
		"x/a": {BaselineTree: "base", Fingerprint: "fp", UnitHash: hashA, PassedCount: 3, VerifiedAt: ts},
		// Zero-test proof (#104) must never be written.
		"x/zero": {BaselineTree: "base", Fingerprint: "fp", UnitHash: "hz", PassedCount: 0, VerifiedAt: ts},
	})
	if _, exists := state.UnitProofs["x/zero"]; exists {
		t.Fatalf("zero-test proof must not be cached: %+v", state.UnitProofs)
	}

	if _, ok := LookupUnitPass(state, "x/a", "base", "fp", hashA, true); !ok {
		t.Fatal("expected unit cache hit for x/a")
	}
	if _, ok := LookupUnitPass(state, "x/a", "base", "fp", hashA, false); ok {
		t.Fatal("non-cacheable unit must never hit cache")
	}
	if _, ok := LookupUnitPass(state, "x/a", "other-base", "fp", hashA, true); ok {
		t.Fatal("baseline mismatch must miss")
	}
	if _, ok := LookupUnitPass(state, "x/a", "base", "other-fp", hashA, true); ok {
		t.Fatal("fingerprint mismatch must miss")
	}
	if _, ok := LookupUnitPass(state, "x/a", "base", "fp", hashA2, true); ok {
		t.Fatal("unit hash mismatch must miss")
	}

	// Failure invalidates matching FullEntries, drops matching UnitProofs, and records LastFailedUnits.
	UpsertFullPass(&state, "tree-bad", "fp", ts, 8)
	UpsertFullPass(&state, "tree-ok", "fp", ts, 8)
	InvalidateCacheForFailure(&state, "tree-bad", []string{"x/a", "x/b"})
	if _, ok := LookupFullPass(state, "tree-bad", "fp"); ok {
		t.Fatal("tree-bad full entry must be invalidated")
	}
	if _, ok := LookupFullPass(state, "tree-ok", "fp"); !ok {
		t.Fatal("tree-ok full entry should stay")
	}
	if !reflect.DeepEqual(state.LastFailedUnits, []string{"x/a", "x/b"}) {
		t.Fatalf("last failed = %v", state.LastFailedUnits)
	}
	if _, ok := LookupUnitPass(state, "x/a", "base", "fp", hashA, true); ok {
		t.Fatal("failed unit must not hit cache")
	}

	// Fresh positive pass clears only the passed unit from LastFailedUnits.
	RecordUnitPasses(&state, map[string]UnitProof{
		"x/a": {BaselineTree: "base", Fingerprint: "fp", UnitHash: hashA, PassedCount: 2, VerifiedAt: ts},
	})
	if !reflect.DeepEqual(state.LastFailedUnits, []string{"x/b"}) {
		t.Fatalf("x/a should clear from last failed, got %v", state.LastFailedUnits)
	}
}
