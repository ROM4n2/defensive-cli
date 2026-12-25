package testplan

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func testGoPkg(root, rel, importPath string, opts ...func(*GoImpactPackage)) GoImpactPackage {
	p := GoImpactPackage{
		ImportPath: importPath,
		Dir:        filepath.Join(root, filepath.FromSlash(rel)),
		Module:     &GoImpactModule{Main: true},
	}
	for _, opt := range opts {
		opt(&p)
	}
	return p
}

func withGoFiles(files ...string) func(*GoImpactPackage) {
	return func(p *GoImpactPackage) { p.GoFiles = files }
}

func withTestFiles(files ...string) func(*GoImpactPackage) {
	return func(p *GoImpactPackage) { p.TestGoFiles = files }
}

func withImports(imps ...string) func(*GoImpactPackage) {
	return func(p *GoImpactPackage) { p.Imports = imps }
}

func withTestImports(imps ...string) func(*GoImpactPackage) {
	return func(p *GoImpactPackage) { p.TestImports = imps }
}

func withEmbeds(files ...string) func(*GoImpactPackage) {
	return func(p *GoImpactPackage) { p.EmbedFiles = files }
}

func withTestEmbeds(files ...string) func(*GoImpactPackage) {
	return func(p *GoImpactPackage) { p.TestEmbedFiles = files }
}

func withXTestEmbeds(files ...string) func(*GoImpactPackage) {
	return func(p *GoImpactPackage) { p.XTestEmbedFiles = files }
}

func unitIDs(units []SelectedUnit) []string {
	ids := make([]string, len(units))
	for i, u := range units {
		ids[i] = u.ID
	}
	return ids
}

func unitMap(units []SelectedUnit) map[string]SelectedUnit {
	m := make(map[string]SelectedUnit, len(units))
	for _, u := range units {
		m[u.ID] = u
	}
	return m
}

func TestSelectGoImpactCodeVsTestOnlyAndEmbeds(t *testing.T) {
	root := t.TempDir()
	pkgs := []GoImpactPackage{
		testGoPkg(root, "leaf", "x/leaf", withGoFiles("leaf.go"), withTestFiles("leaf_test.go"), withEmbeds("data.txt"), withTestEmbeds("golden.txt")),
		testGoPkg(root, "mid", "x/mid", withGoFiles("mid.go"), withTestFiles("mid_test.go"), withImports("x/leaf"), withXTestEmbeds("ext.txt")),
		testGoPkg(root, "outer", "x/outer", withGoFiles("outer.go"), withTestFiles("outer_test.go"), withTestImports("x/mid")),
		testGoPkg(root, "cmd/app", "x/cmd/app", withGoFiles("main.go"), withImports("x/leaf")),
		testGoPkg(root, "other1", "x/other1", withGoFiles("a.go"), withTestFiles("a_test.go")),
		testGoPkg(root, "other2", "x/other2", withGoFiles("b.go"), withTestFiles("b_test.go")),
		testGoPkg(root, "other3", "x/other3", withGoFiles("c.go"), withTestFiles("c_test.go")),
	}
	snap, reason, ok := BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatalf("build snapshot failed: %s", reason)
	}

	// Code change propagates through reverse Imports + TestImports; cmd/app has no tests so is excluded from runnable units.
	codeDec := SelectGoImpact(GoImpactInput{
		Changes:          []TreeChange{{Status: "M", Path: "leaf/leaf.go"}},
		ChangeOK:         true,
		OldGraph:         &snap,
		NewGraph:         &snap,
		MaxAffectedRatio: 0.6,
	})
	if codeDec.Fallback {
		t.Fatalf("unexpected fallback: %s", codeDec.FallbackReason)
	}
	if !reflect.DeepEqual(unitIDs(codeDec.Units), []string{"x/leaf", "x/mid", "x/outer"}) {
		t.Fatalf("code units = %v", unitIDs(codeDec.Units))
	}
	for _, u := range codeDec.Units {
		if u.SubTests != nil || !u.Cacheable {
			t.Fatalf("unit %+v must have nil SubTests and Cacheable=true", u)
		}
	}

	// EmbedFiles behaves as code change.
	embedDec := SelectGoImpact(GoImpactInput{
		Changes:          []TreeChange{{Status: "M", Path: "leaf/data.txt"}},
		ChangeOK:         true,
		OldGraph:         &snap,
		NewGraph:         &snap,
		MaxAffectedRatio: 0.6,
	})
	if embedDec.Fallback || !reflect.DeepEqual(unitIDs(embedDec.Units), []string{"x/leaf", "x/mid", "x/outer"}) {
		t.Fatalf("embed decision = %+v", embedDec)
	}

	// testOnly changes (*_test.go, testdata/**, TestEmbedFiles, XTestEmbedFiles) affect only owning package.
	for _, path := range []string{"leaf/leaf_test.go", "leaf/testdata/case.json", "leaf/golden.txt"} {
		dec := SelectGoImpact(GoImpactInput{
			Changes:          []TreeChange{{Status: "M", Path: path}},
			ChangeOK:         true,
			OldGraph:         &snap,
			NewGraph:         &snap,
			MaxAffectedRatio: 0.6,
		})
		if dec.Fallback || !reflect.DeepEqual(unitIDs(dec.Units), []string{"x/leaf"}) {
			t.Fatalf("%s decision = %+v", path, dec)
		}
	}
	xEmbedDec := SelectGoImpact(GoImpactInput{
		Changes:          []TreeChange{{Status: "M", Path: "mid/ext.txt"}},
		ChangeOK:         true,
		OldGraph:         &snap,
		NewGraph:         &snap,
		MaxAffectedRatio: 0.6,
	})
	if xEmbedDec.Fallback || !reflect.DeepEqual(unitIDs(xEmbedDec.Units), []string{"x/mid"}) {
		t.Fatalf("xtest embed decision = %+v", xEmbedDec)
	}
}

func TestSelectGoImpactMergedOldAndNewGraph(t *testing.T) {
	root := t.TempDir()
	oldPkgs := []GoImpactPackage{
		testGoPkg(root, "leaf", "x/leaf", withGoFiles("leaf.go"), withTestFiles("leaf_test.go")),
		testGoPkg(root, "prevdep", "x/prevdep", withGoFiles("d.go"), withTestFiles("d_test.go"), withImports("x/leaf")),
		testGoPkg(root, "p1", "x/p1", withGoFiles("p.go"), withTestFiles("p_test.go")),
		testGoPkg(root, "p2", "x/p2", withGoFiles("p.go"), withTestFiles("p_test.go")),
		testGoPkg(root, "p3", "x/p3", withGoFiles("p.go"), withTestFiles("p_test.go")),
	}
	newPkgs := []GoImpactPackage{
		testGoPkg(root, "leaf", "x/leaf", withGoFiles("leaf.go"), withTestFiles("leaf_test.go")),
		// prevdep removed its import of x/leaf in new graph.
		testGoPkg(root, "prevdep", "x/prevdep", withGoFiles("d.go"), withTestFiles("d_test.go")),
		testGoPkg(root, "p1", "x/p1", withGoFiles("p.go"), withTestFiles("p_test.go")),
		testGoPkg(root, "p2", "x/p2", withGoFiles("p.go"), withTestFiles("p_test.go")),
		testGoPkg(root, "p3", "x/p3", withGoFiles("p.go"), withTestFiles("p_test.go")),
	}
	oldSnap, _, ok := BuildGoGraphSnapshot(root, oldPkgs)
	if !ok {
		t.Fatal("old snap failed")
	}
	newSnap, _, ok := BuildGoGraphSnapshot(root, newPkgs)
	if !ok {
		t.Fatal("new snap failed")
	}
	dec := SelectGoImpact(GoImpactInput{
		Changes:          []TreeChange{{Status: "M", Path: "leaf/leaf.go"}},
		ChangeOK:         true,
		OldGraph:         &oldSnap,
		NewGraph:         &newSnap,
		MaxAffectedRatio: 0.6,
	})
	if dec.Fallback || !reflect.DeepEqual(unitIDs(dec.Units), []string{"x/leaf", "x/prevdep"}) {
		t.Fatalf("merged graph must retain prevdep from old graph: %+v", dec)
	}
}

func TestSelectGoImpactFailClosedFallbacks(t *testing.T) {
	root := t.TempDir()
	pkgs := []GoImpactPackage{
		testGoPkg(root, "a", "x/a", withGoFiles("a.go"), withTestFiles("a_test.go"), func(p *GoImpactPackage) {
			p.IgnoredGoFiles = []string{"ignored.go"}
			p.InvalidGoFiles = []string{"invalid.go"}
			p.CgoFiles = []string{"bridge.go"}
		}),
		testGoPkg(root, "b", "x/b", withGoFiles("b.go"), withTestFiles("b_test.go"), withImports("x/a")),
		testGoPkg(root, "c", "x/c", withGoFiles("c.go"), withTestFiles("c_test.go")),
	}
	snap, _, ok := BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatal("snapshot failed")
	}

	// BuildGoGraphSnapshot rejects package Error and DepsErrors.
	if _, reason, ok := BuildGoGraphSnapshot(root, []GoImpactPackage{{ImportPath: "x/bad", Error: map[string]any{"Err": "boom"}, Module: &GoImpactModule{Main: true}}}); ok || reason == "" {
		t.Fatalf("expected package Error failure, got ok=%v reason=%q", ok, reason)
	}
	if _, reason, ok := BuildGoGraphSnapshot(root, []GoImpactPackage{{ImportPath: "x/bad", DepsErrors: []any{"boom"}, Module: &GoImpactModule{Main: true}}}); ok || reason == "" {
		t.Fatalf("expected DepsErrors failure, got ok=%v reason=%q", ok, reason)
	}

	cases := []struct {
		name   string
		in     GoImpactInput
		needle string
	}{
		{"deleted", GoImpactInput{Changes: []TreeChange{{Status: "D", Path: "a/a.go"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap}, "deleted"},
		{"renamed", GoImpactInput{Changes: []TreeChange{{Status: "R100", Path: "a/a.go"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap}, "renamed"},
		{"unowned", GoImpactInput{Changes: []TreeChange{{Status: "M", Path: "mystery.txt"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap}, "unowned"},
		{"ignored", GoImpactInput{Changes: []TreeChange{{Status: "M", Path: "a/ignored.go"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap}, "ignored"},
		{"invalid", GoImpactInput{Changes: []TreeChange{{Status: "M", Path: "a/invalid.go"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap}, "invalid"},
		{"cgo-file", GoImpactInput{Changes: []TreeChange{{Status: "M", Path: "a/bridge.go"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap}, "cgo"},
		{"native-c", GoImpactInput{Changes: []TreeChange{{Status: "M", Path: "a/foo.c"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap}, "cgo"},
		{"default-shared", GoImpactInput{Changes: []TreeChange{{Status: "M", Path: "go.mod"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap}, "shared"},
		{"custom-shared", GoImpactInput{Changes: []TreeChange{{Status: "M", Path: "scripts/build.sh"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap, SharedPaths: []string{"scripts/**"}}, "shared"},
		{"missing-old-graph", GoImpactInput{Changes: []TreeChange{{Status: "M", Path: "c/c.go"}}, ChangeOK: true, OldGraph: nil, NewGraph: &snap}, "baseline"},
		{"ratio-exceeded", GoImpactInput{Changes: []TreeChange{{Status: "M", Path: "a/a.go"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap, MaxAffectedRatio: 0.6}, "ratio"},
		{"trigger-all", GoImpactInput{Changes: []TreeChange{{Status: "M", Path: "c/c.go"}}, ChangeOK: true, OldGraph: &snap, NewGraph: &snap, Triggers: []ImpactTriggerRule{{Name: "full-schema", Paths: []string{"c/**"}, All: true}}}, "full-schema"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := SelectGoImpact(tc.in)
			if !dec.Fallback || !strings.Contains(strings.ToLower(dec.FallbackReason), tc.needle) {
				t.Fatalf("expected fallback containing %q, got %+v", tc.needle, dec)
			}
		})
	}
}

func TestSelectGoImpactTriggersAlwaysRunAndLastFailed(t *testing.T) {
	root := t.TempDir()
	pkgs := []GoImpactPackage{
		testGoPkg(root, "a", "x/a", withGoFiles("a.go"), withTestFiles("a_test.go")),
		testGoPkg(root, "b", "x/b", withGoFiles("b.go"), withTestFiles("b_test.go")),
		testGoPkg(root, "c", "x/c", withGoFiles("c.go"), withTestFiles("c_test.go")),
		testGoPkg(root, "d", "x/d", withGoFiles("d.go"), withTestFiles("d_test.go")),
		testGoPkg(root, "e", "x/e", withGoFiles("e.go"), withTestFiles("e_test.go")),
		testGoPkg(root, "e2e", "x/e2e", withGoFiles("e2e.go"), withTestFiles("e2e_test.go")),
		testGoPkg(root, "smoke", "x/smoke", withGoFiles("s.go"), withTestFiles("s_test.go")),
	}
	snap, _, ok := BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatal("snapshot failed")
	}
	dec := SelectGoImpact(GoImpactInput{
		Changes:          []TreeChange{{Status: "M", Path: "a/a.go"}},
		ChangeOK:         true,
		OldGraph:         &snap,
		NewGraph:         &snap,
		MaxAffectedRatio: 0.8,
		Triggers: []ImpactTriggerRule{
			{Name: "e2e-edge", Paths: []string{"a/**"}, Packages: []string{"x/e2e"}, Cacheable: false},
		},
		AlwaysRun:       []string{"x/smoke"},
		LastFailedUnits: []string{"x/b"},
	})
	if dec.Fallback {
		t.Fatalf("unexpected fallback: %s", dec.FallbackReason)
	}
	got := unitMap(dec.Units)
	for _, want := range []string{"x/a", "x/b", "x/e2e", "x/smoke"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("missing unit %s in %v", want, unitIDs(dec.Units))
		}
	}
	if !got["x/a"].Cacheable {
		t.Fatalf("graph-selected x/a should be cacheable: %+v", got["x/a"])
	}
	for _, nonCacheable := range []string{"x/b", "x/e2e", "x/smoke"} {
		if got[nonCacheable].Cacheable {
			t.Fatalf("%s must not be cacheable: %+v", nonCacheable, got[nonCacheable])
		}
	}
	if !reflect.DeepEqual(dec.MatchedTriggers, []string{"e2e-edge"}) {
		t.Fatalf("matched triggers = %v", dec.MatchedTriggers)
	}
}

func TestSelectGoImpactNestedEmbedsAndUnresolvedUnits(t *testing.T) {
	root := t.TempDir()
	pkgs := []GoImpactPackage{
		testGoPkg(root, "a", "x/a", withGoFiles("a.go"), withTestFiles("a_test.go"), withEmbeds("testdata/fixture.json", "templates/index.html")),
		testGoPkg(root, "b", "x/b", withGoFiles("b.go"), withTestFiles("b_test.go"), withImports("x/a")),
		testGoPkg(root, "c", "x/c", withGoFiles("c.go"), withTestFiles("c_test.go")),
		testGoPkg(root, "d", "x/d", withGoFiles("d.go"), withTestFiles("d_test.go")),
		testGoPkg(root, "e", "x/e", withGoFiles("e.go"), withTestFiles("e_test.go")),
	}
	snap, reason, ok := BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatalf("build snapshot: %s", reason)
	}

	// Nested production embed under testdata/ must propagate to reverse dependent x/b.
	for _, rel := range []string{"a/testdata/fixture.json", "a/templates/index.html"} {
		dec := SelectGoImpact(GoImpactInput{
			Changes:          []TreeChange{{Status: "M", Path: rel}},
			ChangeOK:         true,
			OldGraph:         &snap,
			NewGraph:         &snap,
			MaxAffectedRatio: 0.6,
		})
		if dec.Fallback || !reflect.DeepEqual(unitIDs(dec.Units), []string{"x/a", "x/b"}) {
			t.Fatalf("%s must propagate to x/b, got %+v", rel, dec)
		}
	}

	// Deleted/missing LastFailedUnits entry must fall back instead of locking out.
	ghost := SelectGoImpact(GoImpactInput{
		Changes:         []TreeChange{{Status: "M", Path: "c/c.go"}},
		ChangeOK:        true,
		OldGraph:        &snap,
		NewGraph:        &snap,
		LastFailedUnits: []string{"x/deleted"},
	})
	if !ghost.Fallback || !strings.Contains(strings.ToLower(ghost.FallbackReason), "last failed") {
		t.Fatalf("expected fallback for missing last_failed unit, got %+v", ghost)
	}

	// Unresolved trigger or always_run package must fall back instead of hashing empty map.
	badTrig := SelectGoImpact(GoImpactInput{
		Changes:  []TreeChange{{Status: "M", Path: "c/c.go"}},
		ChangeOK: true,
		OldGraph: &snap,
		NewGraph: &snap,
		Triggers: []ImpactTriggerRule{{Name: "typo", Paths: []string{"c/**"}, Packages: []string{"./pkg/missing"}, Cacheable: true}},
	})
	if !badTrig.Fallback || !strings.Contains(strings.ToLower(badTrig.FallbackReason), "trigger") {
		t.Fatalf("expected fallback for unresolved trigger package, got %+v", badTrig)
	}
	badAlways := SelectGoImpact(GoImpactInput{
		Changes:   []TreeChange{{Status: "M", Path: "c/c.go"}},
		ChangeOK:  true,
		OldGraph:  &snap,
		NewGraph:  &snap,
		AlwaysRun: []string{"./pkg/missing"},
	})
	if !badAlways.Fallback || !strings.Contains(strings.ToLower(badAlways.FallbackReason), "always_run") {
		t.Fatalf("expected fallback for unresolved always_run package, got %+v", badAlways)
	}
}

func TestSelectGoImpactHonorsTriggerTargetsField(t *testing.T) {
	root := t.TempDir()
	pkgs := []GoImpactPackage{
		testGoPkg(root, "cmd", "x/cmd", withGoFiles("main.go"), withTestFiles("main_test.go")),
		testGoPkg(root, "e2e", "x/e2e", withGoFiles("e2e.go"), withTestFiles("e2e_test.go")),
		testGoPkg(root, "a", "x/a", withGoFiles("a.go"), withTestFiles("a_test.go")),
		testGoPkg(root, "b", "x/b", withGoFiles("b.go"), withTestFiles("b_test.go")),
	}
	snap, reason, ok := BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatalf("build snapshot: %s", reason)
	}
	dec := SelectGoImpact(GoImpactInput{
		Changes:          []TreeChange{{Status: "M", Path: "cmd/main.go"}},
		ChangeOK:         true,
		OldGraph:         &snap,
		NewGraph:         &snap,
		MaxAffectedRatio: 1,
		Triggers: []ImpactTriggerRule{
			{Name: "e2e-cli", Paths: []string{"cmd/**"}, Targets: []string{"./e2e"}, Cacheable: true},
		},
	})
	if dec.Fallback {
		t.Fatalf("unexpected fallback: %s", dec.FallbackReason)
	}
	units := unitMap(dec.Units)
	if e2e, ok := units["x/e2e"]; !ok {
		t.Fatalf("SelectGoImpact dropped trigger.Targets ./e2e: %v", unitIDs(dec.Units))
	} else if !e2e.TreeBoundCache {
		t.Fatalf("cacheable trigger.Targets unit must set TreeBoundCache: %+v", e2e)
	}
}
