package testplan

import (
	"reflect"
	"strings"
	"testing"
)

func TestBuildPythonGraphSnapshotLayoutsAndRisks(t *testing.T) {
	sources := map[string][]byte{
		"src/pkg/__init__.py":     []byte("from .sub import leaf\n"),
		"src/pkg/sub/__init__.py": []byte(""),
		"src/pkg/sub/leaf.py":     []byte("VALUE = 1\n"),
		"tests/conftest.py":       []byte("import pytest\n"),
		"tests/test_leaf.py":      []byte("from pkg.sub import leaf\ndef test_v(): assert leaf.VALUE == 1\n"),
		"tests/other_test.py":     []byte("def test_ok(): assert True\n"),
	}
	snap, reason, ok := BuildPythonGraphSnapshot(sources)
	if !ok || reason != "" {
		t.Fatalf("expected ok snapshot, got ok=%v reason=%q", ok, reason)
	}
	if snap.TotalTestable != 2 {
		t.Fatalf("TotalTestable = %d, want 2", snap.TotalTestable)
	}
	pkgNode := snap.Nodes["src/pkg/__init__.py"]
	if !pkgNode.IsPackage || pkgNode.Module != "pkg" {
		t.Fatalf("unexpected pkg node: %+v", pkgNode)
	}
	if !containsString(pkgNode.Imports, "pkg.sub.leaf") {
		t.Fatalf("expected pkg/__init__.py to import pkg.sub.leaf, got %v", pkgNode.Imports)
	}
	testNode := snap.Nodes["tests/test_leaf.py"]
	if !testNode.IsTest || !containsString(testNode.Imports, "pkg.sub.leaf") {
		t.Fatalf("unexpected test node: %+v", testNode)
	}
	if !snap.Nodes["tests/conftest.py"].IsConftest {
		t.Fatal("expected tests/conftest.py to be flagged IsConftest")
	}

	// Syntax error must fail closed.
	bad := map[string][]byte{
		"src/broken.py": []byte("def broken(:\n"),
	}
	if _, reason, ok := BuildPythonGraphSnapshot(bad); ok || !strings.Contains(reason, "syntax") {
		t.Fatalf("expected syntax failure, got ok=%v reason=%q", ok, reason)
	}

	// Dynamic import risk is recorded on the node.
	dyn := map[string][]byte{
		"src/dyn.py": []byte("import importlib\n"),
	}
	dynSnap, _, ok := BuildPythonGraphSnapshot(dyn)
	if !ok || !reflect.DeepEqual(dynSnap.Nodes["src/dyn.py"].DynamicRisks, []string{"importlib"}) {
		t.Fatalf("expected dynamic risk importlib, got ok=%v node=%+v", ok, dynSnap.Nodes["src/dyn.py"])
	}
}

func TestSelectPythonImpactSelectionAndFallbacks(t *testing.T) {
	baseSources := map[string][]byte{
		"src/app/__init__.py":    []byte(""),
		"src/app/math.py":        []byte("def add(a, b): return a + b\n"),
		"src/app/text.py":        []byte("def upper(s): return s.upper()\n"),
		"src/app/unused.py":      []byte("X = 1\n"),
		"tests/sub/conftest.py":  []byte("VALUE = 1\n"),
		"tests/sub/test_math.py": []byte("from app.math import add\ndef test_add(): assert add(1, 2) == 3\n"),
		"tests/sub/test_more.py": []byte("def test_more(): assert True\n"),
		"tests/test_text.py":     []byte("from app.text import upper\ndef test_u(): assert upper('a') == 'A'\n"),
		"tests/test_a.py":        []byte("def test_a(): assert True\n"),
		"tests/test_b.py":        []byte("def test_b(): assert True\n"),
	}
	baseSnap, reason, ok := BuildPythonGraphSnapshot(baseSources)
	if !ok {
		t.Fatalf("base snapshot failed: %s", reason)
	}

	// 1. Editing production module selects only importing test file and is cacheable.
	dec := SelectPythonImpact(PythonImpactInput{
		Changes:          []TreeChange{{Status: "M", Path: "src/app/math.py"}},
		ChangeOK:         true,
		OldGraph:         &baseSnap,
		NewGraph:         &baseSnap,
		MaxAffectedRatio: 0.6,
	})
	if dec.Fallback {
		t.Fatalf("unexpected fallback: %s", dec.FallbackReason)
	}
	if len(dec.Units) != 1 || dec.Units[0].ID != "tests/sub/test_math.py" || !dec.Units[0].Cacheable {
		t.Fatalf("unexpected units: %+v", dec.Units)
	}
	if dec.TotalTestable != 5 {
		t.Fatalf("TotalTestable = %d, want 5", dec.TotalTestable)
	}

	// 2. old_graph U new_graph catches removed import edge.
	newSources := cloneSources(baseSources)
	newSources["tests/sub/test_math.py"] = []byte("def test_add(): assert True\n")
	newSnap, _, ok := BuildPythonGraphSnapshot(newSources)
	if !ok {
		t.Fatal("new snapshot failed")
	}
	removedEdge := SelectPythonImpact(PythonImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "src/app/math.py"}},
		ChangeOK: true,
		OldGraph: &baseSnap,
		NewGraph: &newSnap,
	})
	if removedEdge.Fallback || len(removedEdge.Units) != 1 || removedEdge.Units[0].ID != "tests/sub/test_math.py" {
		t.Fatalf("expected old_graph edge to select tests/sub/test_math.py, got %+v", removedEdge)
	}

	// 3. Subtree conftest.py propagates only to tests under tests/sub/.
	subConf := SelectPythonImpact(PythonImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "tests/sub/conftest.py"}},
		ChangeOK: true,
		OldGraph: &baseSnap,
		NewGraph: &baseSnap,
	})
	if subConf.Fallback {
		t.Fatalf("unexpected fallback for subtree conftest: %s", subConf.FallbackReason)
	}
	gotIDs := unitIDs(subConf.Units)
	wantIDs := []string{"tests/sub/test_math.py", "tests/sub/test_more.py"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("subtree conftest got %v, want %v", gotIDs, wantIDs)
	}

	// 4. Root or top-level tests/conftest.py falls back to full.
	for _, confPath := range []string{"conftest.py", "tests/conftest.py"} {
		d := SelectPythonImpact(PythonImpactInput{
			Changes:  []TreeChange{{Status: "M", Path: confPath}},
			ChangeOK: true,
			OldGraph: &baseSnap,
			NewGraph: &baseSnap,
		})
		if !d.Fallback {
			t.Fatalf("expected %s to trigger full fallback, got %+v", confPath, d)
		}
	}

	// 5. Dynamic import risk in graph falls back to full.
	dynSources := cloneSources(baseSources)
	dynSources["src/app/math.py"] = []byte("import importlib\ndef add(a, b): return a + b\n")
	dynSnap, _, ok := BuildPythonGraphSnapshot(dynSources)
	if !ok {
		t.Fatal("dyn snapshot failed")
	}
	dynDec := SelectPythonImpact(PythonImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "src/app/math.py"}},
		ChangeOK: true,
		OldGraph: &baseSnap,
		NewGraph: &dynSnap,
	})
	if !dynDec.Fallback || !strings.Contains(dynDec.FallbackReason, "dynamic") {
		t.Fatalf("expected dynamic fallback, got %+v", dynDec)
	}

	// 6. Deletion, rename, shared path, and untriggered non-.py asset fall back.
	for _, tc := range []struct {
		name   string
		change TreeChange
	}{
		{"delete", TreeChange{Status: "D", Path: "src/app/math.py"}},
		{"rename", TreeChange{Status: "R100", Path: "src/app/math.py"}},
		{"shared-pyproject", TreeChange{Status: "M", Path: "pyproject.toml"}},
		{"untriggered-asset", TreeChange{Status: "M", Path: "data/fixtures.csv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := SelectPythonImpact(PythonImpactInput{
				Changes:  []TreeChange{tc.change},
				ChangeOK: true,
				OldGraph: &baseSnap,
				NewGraph: &baseSnap,
			})
			if !d.Fallback {
				t.Fatalf("%s: expected fallback, got %+v", tc.name, d)
			}
		})
	}

	// 7. Non-.py asset covered by trigger selects target (non-cacheable by default).
	trigDec := SelectPythonImpact(PythonImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "data/fixtures.csv"}},
		ChangeOK: true,
		OldGraph: &baseSnap,
		NewGraph: &baseSnap,
		Triggers: []ImpactTriggerRule{{
			Name:    "fixtures",
			Paths:   []string{"data/**"},
			Targets: []string{"tests/test_text.py"},
		}},
	})
	if trigDec.Fallback || len(trigDec.Units) != 1 || trigDec.Units[0].ID != "tests/test_text.py" || trigDec.Units[0].Cacheable {
		t.Fatalf("unexpected trigger decision: %+v", trigDec)
	}

	// 8. Ratio overflow falls back to full.
	ratioDec := SelectPythonImpact(PythonImpactInput{
		Changes:          []TreeChange{{Status: "M", Path: "tests/sub/conftest.py"}},
		ChangeOK:         true,
		OldGraph:         &baseSnap,
		NewGraph:         &baseSnap,
		MaxAffectedRatio: 0.2,
	})
	if !ratioDec.Fallback || !strings.Contains(ratioDec.FallbackReason, "max_affected_ratio") {
		t.Fatalf("expected ratio overflow fallback, got %+v", ratioDec)
	}

	// 9. always_run and last_failed_units are strictly non-cacheable (#116).
	alwaysDec := SelectPythonImpact(PythonImpactInput{
		Changes:         []TreeChange{{Status: "M", Path: "src/app/math.py"}},
		ChangeOK:        true,
		OldGraph:        &baseSnap,
		NewGraph:        &baseSnap,
		AlwaysRun:       []string{"tests/test_a.py"},
		LastFailedUnits: []string{"tests/test_b.py"},
		MaxAffectedRatio: 1.0,
	})
	if alwaysDec.Fallback {
		t.Fatalf("unexpected fallback for always_run/last_failed: %s", alwaysDec.FallbackReason)
	}
	for _, u := range alwaysDec.Units {
		if (u.ID == "tests/test_a.py" || u.ID == "tests/test_b.py") && u.Cacheable {
			t.Fatalf("unit %s must not be cacheable", u.ID)
		}
	}

	// 10. Changed .py missing from both graphs fails closed.
	unownedDec := SelectPythonImpact(PythonImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "src/app/env/settings.py"}},
		ChangeOK: true,
		OldGraph: &baseSnap,
		NewGraph: &baseSnap,
	})
	if !unownedDec.Fallback || !strings.Contains(unownedDec.FallbackReason, "unowned") {
		t.Fatalf("expected unowned .py fallback, got %+v", unownedDec)
	}

	// 11. Top-level app/ package with app/__init__.py must NOT be stripped.
	appPkgSources := map[string][]byte{
		"app/__init__.py":    []byte("FLAG = True\n"),
		"app/math.py":        []byte("def add(a, b): return a + b\n"),
		"tests/test_math.py": []byte("from app.math import add\ndef test_add(): assert add(1, 2) == 3\n"),
		"tests/test_other.py": []byte("def test_o(): assert True\n"),
	}
	appSnap, reason, ok := BuildPythonGraphSnapshot(appPkgSources)
	if !ok {
		t.Fatalf("app pkg snapshot failed: %s", reason)
	}
	if appSnap.Nodes["app/math.py"].Module != "app.math" || appSnap.Nodes["app/__init__.py"].Module != "app" {
		t.Fatalf("app/ package prefix was wrongly stripped: math=%+v init=%+v", appSnap.Nodes["app/math.py"], appSnap.Nodes["app/__init__.py"])
	}
	appInitDec := SelectPythonImpact(PythonImpactInput{
		Changes:          []TreeChange{{Status: "M", Path: "app/__init__.py"}},
		ChangeOK:         true,
		OldGraph:         &appSnap,
		NewGraph:         &appSnap,
		MaxAffectedRatio: 1.0,
	})
	if appInitDec.Fallback || len(appInitDec.Units) != 1 || appInitDec.Units[0].ID != "tests/test_math.py" {
		t.Fatalf("expected app/__init__.py edit to select tests/test_math.py, got %+v", appInitDec)
	}
}

func cloneSources(in map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(in))
	for k, v := range in {
		out[k] = append([]byte(nil), v...)
	}
	return out
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
