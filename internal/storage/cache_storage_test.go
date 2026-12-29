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
		FingerprintParts: &BaselineFingerprintParts{
			Policy:      "full",
			PolicyHash:  "ph",
			CommandHash: "ch",
			ToolsHash:   "th",
			EnvHash:     "eh",
			EnvCategoryHashes: map[string]string{
				"toolchain": "tch",
				"other":     "oh",
			},
		},
		VerifiedAt: "2026-12-24T12:00:00+00:00",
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

	// Legacy baseline JSON without fingerprint_parts stays valid and omits the field on save.
	legacy := rec
	legacy.FingerprintParts = nil
	if err := SaveImpactBaseline(path, legacy); err != nil {
		t.Fatalf("save legacy: %v", err)
	}
	rawLegacy, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawLegacy), "fingerprint_parts") {
		t.Fatalf("expected fingerprint_parts to be omitted when nil: %s", string(rawLegacy))
	}
	gotLegacy, ok := LoadImpactBaseline(path)
	if !ok || gotLegacy.FingerprintParts != nil || !reflect.DeepEqual(gotLegacy, legacy) {
		t.Fatalf("legacy round trip failed: ok=%v got=%+v want=%+v", ok, gotLegacy, legacy)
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

func TestImpactBaselineMultiLangValidation(t *testing.T) {
	dir := t.TempDir()
	path := ImpactBaselinePath(dir)

	// Valid vitest baseline round-trips without Nodes.
	vitestRec := ImpactBaselineRecord{
		Schema:        ImpactBaselineSchema,
		Adapter:       "vitest",
		Tree:          strings.Repeat("b", 40),
		Fingerprint:   "node-fp",
		VerifiedAt:    "2026-12-25T12:00:00+00:00",
		TotalTestable: 2,
		TestFiles:     []string{"src/a.test.ts", "src/b.test.ts"},
	}
	if err := SaveImpactBaseline(path, vitestRec); err != nil {
		t.Fatalf("save vitest: %v", err)
	}
	got, ok := LoadImpactBaseline(path)
	if !ok || !reflect.DeepEqual(got, vitestRec) {
		t.Fatalf("vitest round trip failed: ok=%v got=%+v want=%+v", ok, got, vitestRec)
	}

	// Valid jest baseline round-trips without Nodes.
	jestRec := vitestRec
	jestRec.Adapter = "jest"
	if err := SaveImpactBaseline(path, jestRec); err != nil {
		t.Fatalf("save jest: %v", err)
	}
	if _, ok := LoadImpactBaseline(path); !ok {
		t.Fatal("valid jest baseline rejected")
	}

	// Node baseline with empty TestFiles or TotalTestable <= 0 fails closed.
	invalidCases := []struct {
		name string
		rec  ImpactBaselineRecord
	}{
		{
			name: "vitest-empty-files",
			rec:  ImpactBaselineRecord{Schema: ImpactBaselineSchema, Adapter: "vitest", Tree: strings.Repeat("c", 40), TotalTestable: 1},
		},
		{
			name: "jest-zero-total",
			rec:  ImpactBaselineRecord{Schema: ImpactBaselineSchema, Adapter: "jest", Tree: strings.Repeat("c", 40), TotalTestable: 0, TestFiles: []string{"a.test.js"}},
		},
		{
			name: "jest-count-mismatch",
			rec:  ImpactBaselineRecord{Schema: ImpactBaselineSchema, Adapter: "jest", Tree: strings.Repeat("c", 40), TotalTestable: 2, TestFiles: []string{"a.test.js"}},
		},
		{
			name: "vitest-blank-test-file",
			rec:  ImpactBaselineRecord{Schema: ImpactBaselineSchema, Adapter: "vitest", Tree: strings.Repeat("c", 40), TotalTestable: 1, TestFiles: []string{""}},
		},
		{
			name: "unknown-adapter",
			rec:  ImpactBaselineRecord{Schema: ImpactBaselineSchema, Adapter: "mocha", Tree: strings.Repeat("c", 40), TotalTestable: 1, TestFiles: []string{"a.test.js"}},
		},
		{
			name: "go-empty-nodes",
			rec:  ImpactBaselineRecord{Schema: ImpactBaselineSchema, Adapter: "go", Tree: strings.Repeat("c", 40), TotalTestable: 1, TestFiles: []string{"a_test.go"}},
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := SaveImpactBaseline(path, tc.rec); err != nil {
				t.Fatalf("save: %v", err)
			}
			if _, ok := LoadImpactBaseline(path); ok {
				t.Fatalf("expected load failure for %s", tc.name)
			}
		})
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
