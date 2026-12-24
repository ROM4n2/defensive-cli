package storage

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestImpactBaselineRoundTripAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	path := ImpactBaselinePath(dir)
	rec := ImpactBaselineRecord{
		Schema:      ImpactBaselineSchema,
		Tree:        strings.Repeat("a", 40),
		Fingerprint: "fp123",
		VerifiedAt:  "2026-12-24T12:00:00+00:00",
		Nodes: map[string]BaselineGraphNode{
			"x/a": {ImportPath: "x/a", Dir: "a", HasTests: true, CodeFiles: []string{"a/a.go"}, TestFiles: []string{"a/a_test.go"}},
		},
	}
	if err := SaveImpactBaseline(path, rec); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, ok := LoadImpactBaseline(path)
	if !ok || !reflect.DeepEqual(got, rec) {
		t.Fatalf("round trip failed: ok=%v got=%+v want=%+v", ok, got, rec)
	}

	// Corrupt JSON fails closed.
	if err := os.WriteFile(path, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadImpactBaseline(path); ok {
		t.Fatal("corrupt baseline must fail closed")
	}

	// Oversized file (> 2 MiB) fails closed on load and save.
	big := make([]byte, MaxCacheFileBytes+1)
	if err := os.WriteFile(path, big, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadImpactBaseline(path); ok {
		t.Fatal("oversized baseline must fail closed")
	}
	recBig := rec
	recBig.Fingerprint = strings.Repeat("f", MaxCacheFileBytes+1)
	if err := SaveImpactBaseline(path, recBig); err == nil {
		t.Fatal("oversized baseline save must fail")
	}

	// Non-regular file (directory) fails closed.
	dirPath := filepath.Join(dir, "as-dir.json")
	if err := os.Mkdir(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadImpactBaseline(dirPath); ok {
		t.Fatal("directory baseline must fail closed")
	}

	if err := DiscardImpactBaseline(path); err != nil {
		t.Fatalf("discard: %v", err)
	}
	if err := DiscardImpactBaseline(path); err != nil {
		t.Fatalf("discard missing should succeed: %v", err)
	}
}

func TestUnitCacheStorageRoundTripAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	path := UnitCachePath(dir)
	rec := UnitCacheRecord{
		Schema: UnitCacheSchema,
		FullEntries: []FullPassRecord{
			{Tree: strings.Repeat("a", 40), Fingerprint: "fp", VerifiedAt: "2026-12-24T12:00:00+00:00"},
		},
		UnitProofs: map[string]UnitProofRecord{
			"x/a": {BaselineTree: strings.Repeat("a", 40), Fingerprint: "fp", UnitHash: "uh", PassedCount: 2, VerifiedAt: "2026-12-24T12:00:00+00:00"},
		},
		LastFailedUnits: []string{"x/b"},
	}
	if err := SaveUnitCache(path, rec); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, ok := LoadUnitCache(path)
	if !ok || !reflect.DeepEqual(got, rec) {
		t.Fatalf("round trip failed: ok=%v got=%+v want=%+v", ok, got, rec)
	}

	// Wrong schema fails closed.
	if err := os.WriteFile(path, []byte(`{"schema":99}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadUnitCache(path); ok {
		t.Fatal("wrong schema must fail closed")
	}

	// Oversized file fails closed.
	big := make([]byte, MaxCacheFileBytes+10)
	if err := os.WriteFile(path, big, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadUnitCache(path); ok {
		t.Fatal("oversized unit cache must fail closed")
	}

	if err := DiscardUnitCache(path); err != nil {
		t.Fatalf("discard: %v", err)
	}
}
