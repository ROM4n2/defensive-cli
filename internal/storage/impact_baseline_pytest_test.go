package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadImpactBaselinePytestAndCompatibility(t *testing.T) {
	dir := t.TempDir()
	path := ImpactBaselinePath(dir)

	valid := ImpactBaselineRecord{
		Schema:        ImpactBaselineSchema,
		Adapter:       "pytest",
		Tree:          strings.Repeat("a", 40),
		Fingerprint:   "fp-py-1",
		VerifiedAt:    "2026-12-25T09:00:00+00:00",
		TotalTestable: 1,
		TestFiles:     []string{"tests/test_app.py"},
		PythonNodes: map[string]BaselinePythonNode{
			"src/app.py": {
				Path:   "src/app.py",
				Module: "app",
			},
			"tests/test_app.py": {
				Path:    "tests/test_app.py",
				Module:  "tests.test_app",
				IsTest:  true,
				Imports: []string{"app"},
			},
		},
	}
	if err := SaveImpactBaseline(path, valid); err != nil {
		t.Fatalf("save valid pytest baseline: %v", err)
	}
	got, ok := LoadImpactBaseline(path)
	if !ok || got.Adapter != "pytest" || len(got.PythonNodes) != 2 || got.TotalTestable != 1 {
		t.Fatalf("load valid pytest baseline failed: ok=%v got=%+v", ok, got)
	}

	invalidCases := []struct {
		name string
		rec  ImpactBaselineRecord
	}{
		{
			name: "empty-python-nodes",
			rec: ImpactBaselineRecord{
				Schema: ImpactBaselineSchema, Adapter: "pytest", Tree: "t",
				TotalTestable: 1, TestFiles: []string{"tests/test_a.py"},
			},
		},
		{
			name: "empty-test-files",
			rec: ImpactBaselineRecord{
				Schema: ImpactBaselineSchema, Adapter: "pytest", Tree: "t",
				TotalTestable: 1,
				PythonNodes:   map[string]BaselinePythonNode{"src/a.py": {Path: "src/a.py", Module: "a"}},
			},
		},
		{
			name: "mismatched-total-testable",
			rec: ImpactBaselineRecord{
				Schema: ImpactBaselineSchema, Adapter: "pytest", Tree: "t",
				TotalTestable: 2, TestFiles: []string{"tests/test_a.py"},
				PythonNodes: map[string]BaselinePythonNode{"tests/test_a.py": {Path: "tests/test_a.py", Module: "tests.test_a", IsTest: true}},
			},
		},
		{
			name: "blank-test-file-entry",
			rec: ImpactBaselineRecord{
				Schema: ImpactBaselineSchema, Adapter: "pytest", Tree: "t",
				TotalTestable: 1, TestFiles: []string{" "},
				PythonNodes: map[string]BaselinePythonNode{"tests/test_a.py": {Path: "tests/test_a.py", Module: "tests.test_a", IsTest: true}},
			},
		},
		{
			name: "blank-node-path",
			rec: ImpactBaselineRecord{
				Schema: ImpactBaselineSchema, Adapter: "pytest", Tree: "t",
				TotalTestable: 1, TestFiles: []string{"tests/test_a.py"},
				PythonNodes: map[string]BaselinePythonNode{"k": {Path: "", Module: "a"}},
			},
		},
		{
			name: "unknown-adapter",
			rec: ImpactBaselineRecord{
				Schema: ImpactBaselineSchema, Adapter: "ruby", Tree: "t",
				TotalTestable: 1, TestFiles: []string{"test_a.rb"},
			},
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".json")
			if err := SaveImpactBaseline(p, tc.rec); err != nil {
				t.Fatalf("save: %v", err)
			}
			if _, ok := LoadImpactBaseline(p); ok {
				t.Fatalf("%s: expected LoadImpactBaseline to reject record", tc.name)
			}
		})
	}

	// Ensure oversized baseline (>2 MiB) is rejected.
	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, make([]byte, MaxCacheFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadImpactBaseline(big); ok {
		t.Fatal("expected oversized baseline to be rejected")
	}
}
