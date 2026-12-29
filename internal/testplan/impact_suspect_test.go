package testplan

import "testing"

func TestGoAutoSuspectGuard(t *testing.T) {
	snap := GoGraphSnapshot{
		Nodes: map[string]GoGraphNode{
			"example.com/a": {
				ImportPath: "example.com/a", Dir: "pkg/a", HasTests: true,
				CodeFiles: []string{"pkg/a/a.go"}, TestFiles: []string{"pkg/a/a_test.go"},
			},
			"example.com/b": {
				ImportPath: "example.com/b", Dir: "pkg/b", HasTests: true,
				CodeFiles: []string{"pkg/b/b.go"}, TestFiles: []string{"pkg/b/b_test.go"},
				// Transitive runtime/pprof -> os/exec in TestImports must NOT trigger auto-suspect.
				TestImports: []string{"os/exec"},
			},
			"example.com/c": {
				ImportPath: "example.com/c", Dir: "pkg/c", HasTests: true,
				CodeFiles: []string{"pkg/c/c.go"}, TestFiles: []string{"pkg/c/c_test.go"},
			},
			"example.com/d": {
				ImportPath: "example.com/d", Dir: "pkg/d", HasTests: true,
				CodeFiles: []string{"pkg/d/d.go"}, TestFiles: []string{"pkg/d/d_test.go"},
			},
			"example.com/e2e": {
				ImportPath: "example.com/e2e", Dir: "tests/e2e", HasTests: true,
				TestFiles: []string{"tests/e2e/cli_test.go"}, DirectTestExec: true,
			},
		},
	}

	// Production change in auto mode force-includes non-cacheable e2e package.
	dec := SelectGoImpact(GoImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "pkg/a/a.go"}},
		ChangeOK: true, OldGraph: &snap, NewGraph: &snap, AutoMode: true,
	})
	if dec.Fallback || len(dec.Units) != 2 {
		t.Fatalf("expected 2 units (pkg/a + e2e), got %+v", dec)
	}
	foundSuspect := false
	for _, u := range dec.Units {
		if u.ID == "example.com/e2e" {
			foundSuspect = true
			if u.Cacheable {
				t.Fatalf("suspect unit must be non-cacheable: %+v", u)
			}
		}
	}
	if !foundSuspect {
		t.Fatalf("expected example.com/e2e in %+v", dec.Units)
	}

	// Test-only change in auto mode does NOT force-include suspect e2e package.
	testOnly := SelectGoImpact(GoImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "pkg/a/a_test.go"}},
		ChangeOK: true, OldGraph: &snap, NewGraph: &snap, AutoMode: true,
	})
	if testOnly.Fallback || len(testOnly.Units) != 1 || testOnly.Units[0].ID != "example.com/a" {
		t.Fatalf("test-only change should select only pkg/a, got %+v", testOnly)
	}

	// Reviewed mode (!AutoMode) does NOT auto-suspect.
	reviewed := SelectGoImpact(GoImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "pkg/a/a.go"}},
		ChangeOK: true, OldGraph: &snap, NewGraph: &snap, AutoMode: false,
	})
	if reviewed.Fallback || len(reviewed.Units) != 1 || reviewed.Units[0].ID != "example.com/a" {
		t.Fatalf("reviewed mode should not auto-suspect, got %+v", reviewed)
	}
}

func TestPythonAutoSuspectGuard(t *testing.T) {
	snap := PythonGraphSnapshot{
		TestFiles:     []string{"tests/test_a.py", "tests/test_b.py", "tests/test_c.py", "tests/test_cli.py", "tests/integration/test_flow.py"},
		TotalTestable: 5,
		Nodes: map[string]PythonGraphNode{
			"src/a.py":                     {Path: "src/a.py", Module: "a"},
			"tests/test_a.py":              {Path: "tests/test_a.py", Module: "tests.test_a", IsTest: true, Imports: []string{"a"}},
			"tests/test_b.py":              {Path: "tests/test_b.py", Module: "tests.test_b", IsTest: true},
			"tests/test_c.py":              {Path: "tests/test_c.py", Module: "tests.test_c", IsTest: true},
			"tests/test_cli.py":            {Path: "tests/test_cli.py", Module: "tests.test_cli", IsTest: true, SubprocessRisk: true},
			"tests/integration/test_flow.py": {Path: "tests/integration/test_flow.py", Module: "tests.integration.test_flow", IsTest: true},
		},
	}

	dec := SelectPythonImpact(PythonImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "src/a.py"}},
		ChangeOK: true, OldGraph: &snap, NewGraph: &snap, AutoMode: true,
	})
	if dec.Fallback || len(dec.Units) != 3 {
		t.Fatalf("expected 3 units (test_a + test_cli + integration), got %+v", dec)
	}
	for _, u := range dec.Units {
		if (u.ID == "tests/test_cli.py" || u.ID == "tests/integration/test_flow.py") && u.Cacheable {
			t.Fatalf("suspect python test must be non-cacheable: %+v", u)
		}
	}

	testOnly := SelectPythonImpact(PythonImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "tests/test_a.py"}},
		ChangeOK: true, OldGraph: &snap, NewGraph: &snap, AutoMode: true,
	})
	if testOnly.Fallback || len(testOnly.Units) != 1 || testOnly.Units[0].ID != "tests/test_a.py" {
		t.Fatalf("test-only python edit should not auto-suspect, got %+v", testOnly)
	}
}

func TestNodeAutoSuspectGuard(t *testing.T) {
	known := []string{"src/a.test.ts", "src/b.test.ts", "src/c.test.ts", "e2e/app.test.ts"}
	dec := SelectNodeImpact(NodeImpactInput{
		Adapter: "vitest", Changes: []TreeChange{{Status: "M", Path: "src/a.ts"}},
		ChangeOK: true, RelatedFiles: []string{"src/a.test.ts"}, RelatedOK: true,
		TotalTestable: 4, KnownTestFiles: known, AutoMode: true,
	})
	if dec.Fallback || len(dec.Units) != 2 {
		t.Fatalf("expected 2 units (a.test.ts + e2e/app.test.ts), got %+v", dec)
	}
	for _, u := range dec.Units {
		if u.Cacheable {
			t.Fatalf("node unit must remain non-cacheable: %+v", u)
		}
	}

	testOnly := SelectNodeImpact(NodeImpactInput{
		Adapter: "vitest", Changes: []TreeChange{{Status: "M", Path: "src/a.test.ts"}},
		ChangeOK: true, RelatedFiles: []string{"src/a.test.ts"}, RelatedOK: true,
		TotalTestable: 4, KnownTestFiles: known, AutoMode: true,
	})
	if testOnly.Fallback || len(testOnly.Units) != 1 || testOnly.Units[0].ID != "src/a.test.ts" {
		t.Fatalf("test-only node edit should not auto-suspect, got %+v", testOnly)
	}
}

func TestBuildGoGraphSnapshotDirectTestExecIgnoresSyntheticDeps(t *testing.T) {
	root := t.TempDir()
	pkgs := []GoImpactPackage{
		{
			ImportPath: "example.com/pure", Dir: root + "/pure", Name: "pure",
			Module: &GoImpactModule{Main: true}, GoFiles: []string{"p.go"}, TestGoFiles: []string{"p_test.go"},
			TestImports: []string{"testing"},
		},
		{
			ImportPath: "example.com/pure [example.com/pure.test]", Dir: root + "/pure", Name: "pure",
			ForTest: "example.com/pure", Module: &GoImpactModule{Main: true},
			GoFiles: []string{"p.go", "p_test.go"}, TestGoFiles: []string{"p_test.go"},
		},
		{
			ImportPath: "example.com/pure.test", Dir: root + "/pure", Name: "main",
			Module: &GoImpactModule{Main: true}, Deps: []string{"testing", "runtime/pprof", "os/exec"},
		},
		{
			ImportPath: "example.com/execpkg", Dir: root + "/execpkg", Name: "execpkg",
			Module: &GoImpactModule{Main: true}, XTestGoFiles: []string{"e_test.go"},
			XTestImports: []string{"os/exec", "testing"},
		},
	}
	snap, reason, ok := BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatalf("snapshot failed: %s", reason)
	}
	if snap.Nodes["example.com/pure"].DirectTestExec {
		t.Fatalf("synthetic .test Deps must not set DirectTestExec: %+v", snap.Nodes["example.com/pure"])
	}
	for _, cf := range snap.Nodes["example.com/pure"].CodeFiles {
		if cf == "pure/p_test.go" {
			t.Fatalf("ForTest variant leaked test file into CodeFiles: %+v", snap.Nodes["example.com/pure"].CodeFiles)
		}
	}
	if !snap.Nodes["example.com/execpkg"].DirectTestExec {
		t.Fatalf("direct XTestImports os/exec must set DirectTestExec: %+v", snap.Nodes["example.com/execpkg"])
	}
}

func TestMultiModuleGoScopedAutoSuspectAndCrossModuleEdges(t *testing.T) {
	root := t.TempDir()
	pkgs := []GoImpactPackage{
		{
			ImportPath: "example.com/root/shared", Dir: root + "/shared", ModuleDir: "",
			Module: &GoImpactModule{Main: true}, GoFiles: []string{"s.go"}, TestGoFiles: []string{"s_test.go"},
		},
		{
			ImportPath: "example.com/root/e2e", Dir: root + "/tests/e2e", ModuleDir: "",
			Module: &GoImpactModule{Main: true}, TestGoFiles: []string{"e2e_test.go"}, TestImports: []string{"os/exec"},
		},
		{
			ImportPath: "example.com/uiapp/view", Dir: root + "/ui-app/view", ModuleDir: "ui-app",
			Module: &GoImpactModule{Main: true}, GoFiles: []string{"v.go"}, TestGoFiles: []string{"v_test.go"},
			Imports: []string{"example.com/root/shared"},
		},
		{
			ImportPath: "example.com/uiapp/other1", Dir: root + "/ui-app/other1", ModuleDir: "ui-app",
			Module: &GoImpactModule{Main: true}, GoFiles: []string{"o1.go"}, TestGoFiles: []string{"o1_test.go"},
		},
		{
			ImportPath: "example.com/uiapp/other2", Dir: root + "/ui-app/other2", ModuleDir: "ui-app",
			Module: &GoImpactModule{Main: true}, GoFiles: []string{"o2.go"}, TestGoFiles: []string{"o2_test.go"},
		},
	}
	snap, reason, ok := BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatalf("multi-module snapshot failed: %s", reason)
	}

	// 1. Editing ui-app/view/v.go selects ONLY ui-app/view and must NOT pull root tests/e2e.
	uiOnly := SelectGoImpact(GoImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "ui-app/view/v.go"}},
		ChangeOK: true, OldGraph: &snap, NewGraph: &snap, AutoMode: true,
	})
	if uiOnly.Fallback || len(uiOnly.Units) != 1 || uiOnly.Units[0].ID != "example.com/uiapp/view" || uiOnly.Units[0].ModuleDir != "ui-app" {
		t.Fatalf("isolated ui-app edit unexpected selection: %+v", uiOnly)
	}

	// 2. Editing root/shared/s.go propagates across modules to ui-app/view AND includes root e2e suspect.
	crossMod := SelectGoImpact(GoImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "shared/s.go"}},
		ChangeOK: true, OldGraph: &snap, NewGraph: &snap, AutoMode: true,
	})
	if crossMod.Fallback || len(crossMod.Units) != 3 {
		t.Fatalf("cross-module edit expected 3 units (shared + e2e + ui-app/view), got %+v", crossMod)
	}

	// 3. Editing nested ui-app/go.mod falls back to full suite.
	modEdit := SelectGoImpact(GoImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "ui-app/go.mod"}},
		ChangeOK: true, OldGraph: &snap, NewGraph: &snap, AutoMode: true,
	})
	if !modEdit.Fallback || !containsFoldTest(modEdit.FallbackReason, "shared path changed") {
		t.Fatalf("nested go.mod edit must fall back full, got %+v", modEdit)
	}

	// 4. Duplicate import path across modules fails closed.
	dupPkgs := []GoImpactPackage{
		{ImportPath: "example.com/dup", Dir: root + "/a", ModuleDir: "", Module: &GoImpactModule{Main: true}, GoFiles: []string{"a.go"}},
		{ImportPath: "example.com/dup", Dir: root + "/b/dup", ModuleDir: "b", Module: &GoImpactModule{Main: true}, GoFiles: []string{"b.go"}},
	}
	if _, reason, ok := BuildGoGraphSnapshot(root, dupPkgs); ok || !containsFoldTest(reason, "duplicate import path") {
		t.Fatalf("expected duplicate import path rejection, got ok=%v reason=%q", ok, reason)
	}
}

func containsFoldTest(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
