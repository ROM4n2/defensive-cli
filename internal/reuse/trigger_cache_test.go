package reuse

import "testing"

func TestTreeBoundUnitHashRejectsLegacyAndDifferentTreeProofs(t *testing.T) {
	id := "example.com/target"
	argv := []string{"go", "test", "-count=1", id}
	legacy := ComputeUnitHash(id, argv, map[string]string{"target/target_test.go": "same-blob"})
	tree1 := ComputeTreeBoundUnitHash(id, argv, "tree1")
	tree2 := ComputeTreeBoundUnitHash(id, argv, "tree2")
	if tree1 == "" || tree1 == tree2 || tree1 == legacy || tree2 == legacy {
		t.Fatalf("tree-bound proof must have distinct identities from all legacy and other-tree proofs")
	}
	if got := ComputeTreeBoundUnitHash(id, argv, "tree1"); got != tree1 {
		t.Fatal("same tree must produce a stable key")
	}
	if got := ComputeTreeBoundUnitHash(id, argv, ""); got != "" {
		t.Fatal("missing tree must not produce an eligible key")
	}
	ts := "2026-12-24T10:00:00+00:00"
	var state UnitCacheState
	RecordUnitPasses(&state, map[string]UnitProof{
		id: {BaselineTree: "base", Fingerprint: "fp", UnitHash: legacy, PassedCount: 1, VerifiedAt: ts},
	})
	if _, ok := LookupUnitPass(state, id, "base", "fp", tree1, true); ok {
		t.Fatal("legacy import-only proof must miss after upgrading")
	}
	RecordUnitPasses(&state, map[string]UnitProof{
		id: {BaselineTree: "base", Fingerprint: "fp", UnitHash: tree1, PassedCount: 1, VerifiedAt: ts},
	})
	if _, ok := LookupUnitPass(state, id, "base", "fp", tree1, true); !ok {
		t.Fatal("same tree-bound proof must hit")
	}
	if _, ok := LookupUnitPass(state, id, "base", "fp", tree2, true); ok {
		t.Fatal("different tree must miss regardless of native dependency blobs")
	}
}
