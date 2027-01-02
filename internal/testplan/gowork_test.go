package testplan

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestGoModuleDirsRootlessGoWork(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "go.work", "go 1.24\n\nuse (\n\t./modA\n\t./modB\n)\n")
	writeTestFile(t, root, "modB/go.mod", "module example.com/modB\n")
	writeTestFile(t, root, "modA/go.mod", "module example.com/modA\n")
	for _, ignored := range []string{"vendor/x", "testdata/fx", "node_modules/pkg", ".hidden/m"} {
		writeTestFile(t, root, ignored+"/go.mod", "module example.com/ignored\n")
	}
	dirs := GoModuleDirs(root)
	got := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		rel, err := filepath.Rel(resolve(root), dir)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, filepath.ToSlash(rel))
	}
	if !reflect.DeepEqual(got, []string{"modA", "modB"}) {
		t.Fatalf("GoModuleDirs = %v, want [modA modB]", got)
	}
}

func TestBuildGoGraphSnapshotGoWorkCrossModuleOwnership(t *testing.T) {
	root := t.TempDir()
	resolvedRoot := resolve(root)
	modADir := filepath.Join(resolvedRoot, "modA")
	modBDir := filepath.Join(resolvedRoot, "modB")

	// Simulate go list -deps -test emitted across two workspace modules where
	// modB imports modA without replace: the modB probe stamps ModuleDir="modB"
	// on modA packages, while Module.Dir still points to modA.
	pkgs := []GoImpactPackage{
		{
			ImportPath: "example.com/modA/lib",
			Dir:        filepath.Join(modADir, "lib"),
			Name:       "lib",
			ModuleDir:  "modA",
			Module:     &GoImpactModule{Main: true, Dir: modADir},
			GoFiles:    []string{"lib.go"},
		},
		{
			ImportPath:  "example.com/modA/lib [example.com/modA/lib.test]",
			Dir:         filepath.Join(modADir, "lib"),
			Name:        "lib",
			ForTest:     "example.com/modA/lib",
			ModuleDir:   "modA",
			Module:      &GoImpactModule{Main: true, Dir: modADir},
			GoFiles:     []string{"lib.go"},
			TestGoFiles: []string{"lib_test.go"},
			TestImports: []string{"testing"},
		},
		{
			ImportPath: "example.com/modB/svc",
			Dir:        filepath.Join(modBDir, "svc"),
			Name:       "svc",
			ModuleDir:  "modB",
			Module:     &GoImpactModule{Main: true, Dir: modBDir},
			GoFiles:    []string{"svc.go"},
			Imports:    []string{"example.com/modA/lib"},
			Deps:       []string{"example.com/modA/lib"},
		},
		{
			ImportPath:  "example.com/modB/svc [example.com/modB/svc.test]",
			Dir:         filepath.Join(modBDir, "svc"),
			Name:        "svc",
			ForTest:     "example.com/modB/svc",
			ModuleDir:   "modB",
			Module:      &GoImpactModule{Main: true, Dir: modBDir},
			GoFiles:     []string{"svc.go"},
			TestGoFiles: []string{"svc_test.go"},
			TestImports: []string{"testing"},
		},
		{
			// Emitted again during modB's -deps probe with stale ModuleDir="modB"!
			ImportPath: "example.com/modA/lib",
			Dir:        filepath.Join(modADir, "lib"),
			Name:       "lib",
			ModuleDir:  "modB",
			Module:     &GoImpactModule{Main: true, Dir: modADir},
			GoFiles:    []string{"lib.go"},
		},
	}

	snap, reason, ok := BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatalf("expected cross-module go.work snapshot to succeed, got reason=%q", reason)
	}
	libNode := snap.Nodes["example.com/modA/lib"]
	if libNode.ModuleDir != "modA" || !libNode.HasTests {
		t.Fatalf("modA node = %+v, want ModuleDir=modA HasTests=true", libNode)
	}
	if !reflect.DeepEqual(libNode.CodeFiles, []string{"modA/lib/lib.go"}) {
		t.Fatalf("modA CodeFiles = %v", libNode.CodeFiles)
	}
	if !reflect.DeepEqual(libNode.TestFiles, []string{"modA/lib/lib_test.go"}) {
		t.Fatalf("modA TestFiles = %v", libNode.TestFiles)
	}
	svcNode := snap.Nodes["example.com/modB/svc"]
	if svcNode.ModuleDir != "modB" || !svcNode.HasTests {
		t.Fatalf("modB node = %+v, want ModuleDir=modB HasTests=true", svcNode)
	}
	// Verify reverse dependency propagates modA/lib -> modB/svc.
	dec := SelectGoImpact(GoImpactInput{
		Changes:          []TreeChange{{Status: "M", Path: "modA/lib/lib.go"}},
		ChangeOK:         true,
		OldGraph:         &snap,
		NewGraph:         &snap,
		MaxAffectedRatio: 1.0,
	})
	if dec.Fallback {
		t.Fatalf("unexpected fallback: %s", dec.FallbackReason)
	}
	gotIDs := []string{}
	for _, u := range dec.Units {
		gotIDs = append(gotIDs, u.ID)
	}
	if !reflect.DeepEqual(gotIDs, []string{"example.com/modA/lib", "example.com/modB/svc"}) {
		t.Fatalf("selected units = %v", gotIDs)
	}
}
