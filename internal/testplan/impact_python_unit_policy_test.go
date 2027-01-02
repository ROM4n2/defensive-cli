package testplan

import (
	"strings"
	"testing"
)

func TestEvaluatePythonUnitCachePolicy(t *testing.T) {
	sources := map[string][]byte{
		"src/app/__init__.py":      []byte(""),
		"src/app/math.py":          []byte("def add(a, b): return a + b\n"),
		"tests/test_plain.py":      []byte("def test_ok(): assert True\n"),
		"tests/test_always.py":     []byte("def test_ok(): assert True\n"),
		"tests/test_failed.py":     []byte("def test_ok(): assert True\n"),
		"tests/test_subproc.py":    []byte("import subprocess\ndef test_s(): subprocess.run(['echo'])\n"),
		"tests/e2e/test_flow.py":   []byte("def test_e(): assert True\n"),
		"tests/test_uncached.py":   []byte("def test_u(): assert True\n"),
		"tests/test_treebound.py":  []byte("def test_t(): assert True\n"),
		"tests/conftest.py":        []byte("VAL = 1\n"),
		"tests/sub/conftest.py":    []byte("VAL = 2\n"),
		"tests/sub/test_nested.py": []byte("def test_n(): assert True\n"),
	}
	snap, reason, ok := BuildPythonGraphSnapshot(sources)
	if !ok {
		t.Fatalf("BuildPythonGraphSnapshot failed: %s", reason)
	}

	triggers := []ImpactTriggerRule{
		{Name: "uncached", Paths: []string{"assets/**"}, Targets: []string{"tests/test_uncached.py"}, Cacheable: false},
		{Name: "cached", Paths: []string{"schemas/**"}, Targets: []string{"tests/test_treebound.py"}, Cacheable: true},
		{Name: "all", Paths: []string{"global/**"}, All: true},
	}

	cases := []struct {
		name      string
		in        PythonUnitCachePolicyInput
		cacheable bool
		treeBound bool
		wantSub   string
	}{
		{
			name: "plain cacheable",
			in: PythonUnitCachePolicyInput{
				UnitID: "tests/test_plain.py", NewGraph: &snap, Triggers: triggers, AutoMode: true,
			},
			cacheable: true,
		},
		{
			name: "always_run excluded",
			in: PythonUnitCachePolicyInput{
				UnitID: "tests/test_always.py", NewGraph: &snap, AlwaysRun: []string{"tests/test_always.py"},
			},
			cacheable: false, wantSub: "always_run",
		},
		{
			name: "last_failed excluded",
			in: PythonUnitCachePolicyInput{
				UnitID: "tests/test_failed.py", NewGraph: &snap, LastFailedUnits: []string{"tests/test_failed.py"},
			},
			cacheable: false, wantSub: "last_failed",
		},
		{
			name: "auto-mode subprocess suspect excluded",
			in: PythonUnitCachePolicyInput{
				UnitID: "tests/test_subproc.py", NewGraph: &snap, AutoMode: true,
			},
			cacheable: false, wantSub: "auto-suspect",
		},
		{
			name: "reviewed-mode subprocess suspect allowed",
			in: PythonUnitCachePolicyInput{
				UnitID: "tests/test_subproc.py", NewGraph: &snap, AutoMode: false,
			},
			cacheable: true,
		},
		{
			name: "auto-mode e2e path suspect excluded",
			in: PythonUnitCachePolicyInput{
				UnitID: "tests/e2e/test_flow.py", NewGraph: &snap, AutoMode: true,
			},
			cacheable: false, wantSub: "auto-suspect",
		},
		{
			name: "old-graph subprocess suspect excluded in auto mode",
			in: PythonUnitCachePolicyInput{
				UnitID: "tests/test_plain.py", OldGraph: &PythonGraphSnapshot{Nodes: map[string]PythonGraphNode{
					"tests/test_plain.py": {Path: "tests/test_plain.py", IsTest: true, SubprocessRisk: true},
				}}, NewGraph: &snap, AutoMode: true,
			},
			cacheable: false, wantSub: "auto-suspect",
		},
		{
			name: "non-cacheable trigger excluded",
			in: PythonUnitCachePolicyInput{
				UnitID: "tests/test_uncached.py", NewGraph: &snap, Triggers: triggers,
			},
			cacheable: false, wantSub: "non-cacheable trigger",
		},
		{
			name: "cacheable trigger tree-bound",
			in: PythonUnitCachePolicyInput{
				UnitID: "tests/test_treebound.py", NewGraph: &snap, Triggers: triggers,
			},
			cacheable: true, treeBound: true,
		},
		{
			name: "conftest rejected",
			in: PythonUnitCachePolicyInput{
				UnitID: "tests/conftest.py", NewGraph: &snap,
			},
			cacheable: false, wantSub: "not a python test file",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluatePythonUnitCachePolicy(tc.in)
			if got.Cacheable != tc.cacheable || got.TreeBoundCache != tc.treeBound {
				t.Fatalf("got %+v, want cacheable=%v treeBound=%v", got, tc.cacheable, tc.treeBound)
			}
			if tc.wantSub != "" && !strings.Contains(got.Reason, tc.wantSub) {
				t.Fatalf("reason %q missing %q", got.Reason, tc.wantSub)
			}
		})
	}

	// Ensure SelectPythonImpact shares EvaluatePythonUnitCachePolicy for tree-bound triggers.
	dec := SelectPythonImpact(PythonImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "schemas/api.json"}},
		ChangeOK: true,
		OldGraph: &snap,
		NewGraph: &snap,
		Triggers: triggers,
	})
	if dec.Fallback || len(dec.Units) != 1 || !dec.Units[0].Cacheable || !dec.Units[0].TreeBoundCache {
		t.Fatalf("expected cacheable tree-bound trigger unit from SelectPythonImpact, got %+v", dec)
	}
}

func TestPythonImpactDeltaDisqualifierAndDynamicRisks(t *testing.T) {
	triggers := []ImpactTriggerRule{
		{Name: "data", Paths: []string{"data/**"}, Targets: []string{"tests/test_a.py"}, Cacheable: true},
		{Name: "all", Paths: []string{"migrations/**"}, All: true},
	}
	for _, tc := range []struct {
		name    string
		changes []TreeChange
		shared  []string
		wantSub string
	}{
		{"ok python edit", []TreeChange{{Status: "M", Path: "src/app/math.py"}}, nil, ""},
		{"ok subtree conftest", []TreeChange{{Status: "M", Path: "tests/sub/conftest.py"}}, nil, ""},
		{"ok triggered non-py", []TreeChange{{Status: "M", Path: "data/items.json"}}, nil, ""},
		{"deleted file", []TreeChange{{Status: "D", Path: "src/app/math.py"}}, nil, "deleted"},
		{"renamed file", []TreeChange{{Status: "R100", Path: "src/app/math.py"}}, nil, "renamed"},
		{"copied file", []TreeChange{{Status: "C100", Path: "src/app/math.py"}}, nil, "renamed"},
		{"python shared path", []TreeChange{{Status: "M", Path: "pyproject.toml"}}, nil, "shared path"},
		{"custom shared path", []TreeChange{{Status: "M", Path: "src/shared.py"}}, []string{"src/shared.py"}, "shared path"},
		{"root conftest", []TreeChange{{Status: "M", Path: "conftest.py"}}, nil, "root conftest"},
		{"tests root conftest", []TreeChange{{Status: "M", Path: "tests/conftest.py"}}, nil, "root conftest"},
		{"all trigger", []TreeChange{{Status: "M", Path: "migrations/001.sql"}}, nil, "trigger matched full suite"},
		{"untriggered non-py", []TreeChange{{Status: "M", Path: "README.md"}}, nil, "non-python file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := PythonImpactDeltaDisqualifier(tc.changes, tc.shared, triggers)
			if tc.wantSub == "" && got != "" {
				t.Fatalf("expected clean delta, got %q", got)
			}
			if tc.wantSub != "" && !strings.Contains(got, tc.wantSub) {
				t.Fatalf("got %q, want substring %q", got, tc.wantSub)
			}
		})
	}

	dynSnap := PythonGraphSnapshot{
		Nodes: map[string]PythonGraphNode{
			"src/b.py": {Path: "src/b.py", DynamicRisks: []string{"__import__"}},
			"src/a.py": {Path: "src/a.py", DynamicRisks: []string{"importlib"}},
		},
	}
	reason, risky := CheckPythonGraphDynamicRisks(&dynSnap)
	if !risky || !strings.Contains(reason, "src/a.py") {
		t.Fatalf("expected deterministic first risk in src/a.py, got risky=%v reason=%q", risky, reason)
	}
}
