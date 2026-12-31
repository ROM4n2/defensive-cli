package testplan

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestImpactReverseClosureIncludesTestOnlyImports(t *testing.T) {
	root := t.TempDir()
	dir := func(name string) string { return filepath.Join(root, name) }
	packages := []GoImpactPackage{
		{ImportPath: "x/leaf", Dir: dir("leaf"), GoFiles: []string{"leaf.go"}, Module: &GoImpactModule{Main: true}},
		{ImportPath: "x/mid", Dir: dir("mid"), GoFiles: []string{"mid.go"}, Imports: []string{"x/leaf"}, Module: &GoImpactModule{Main: true}},
		{ImportPath: "x/outer", Dir: dir("outer"), GoFiles: []string{"outer.go"}, TestImports: []string{"x/mid"}, Module: &GoImpactModule{Main: true}},
		{ImportPath: "x/leaf [x/outer.test]", ForTest: "x/outer", Dir: dir("leaf"), GoFiles: []string{"leaf.go"}, Module: &GoImpactModule{Main: true}},
		{ImportPath: "x/other", Dir: dir("other"), GoFiles: []string{"other.go"}, Module: &GoImpactModule{Main: true}},
	}
	got, ok := GoImpactCandidates(root, packages, []string{"leaf/leaf.go"})
	if !ok || !reflect.DeepEqual(got, []string{"x/leaf", "x/mid", "x/outer"}) {
		t.Fatalf("unexpected candidates: %v %t", got, ok)
	}
	if _, ok := GoImpactCandidates(root, packages, []string{"unknown.go"}); ok {
		t.Fatal("unknown file must not imply coverage")
	}
}

func TestBuildGoGraphSnapshotBackfillsMissingPlainNodeFromForTestVariant(t *testing.T) {
	root := t.TempDir()
	dir := func(name string) string { return filepath.Join(root, name) }
	// Single-package `go list -deps -test ./pkg` with an xtest cycle (pkg_test -> helper -> pkg)
	// can emit helper [pkg.test] without emitting a plain helper node.
	variantOnly := []GoImpactPackage{
		{
			ImportPath: "x/pkg", Dir: dir("pkg"), Name: "pkg",
			GoFiles: []string{"pkg.go"}, XTestGoFiles: []string{"pkg_test.go"},
			XTestImports: []string{"x/helper"}, Module: &GoImpactModule{Main: true},
		},
		{
			ImportPath: "x/helper [x/pkg.test]", ForTest: "x/pkg", Dir: dir("helper"), Name: "helper",
			GoFiles: []string{"helper.go"}, EmbedFiles: []string{"data.txt"},
			Imports: []string{"x/pkg"}, Deps: []string{"x/pkg"}, Module: &GoImpactModule{Main: true},
		},
	}
	snapVariant, reason, ok := BuildGoGraphSnapshot(root, variantOnly)
	if !ok {
		t.Fatalf("unexpected error: %s", reason)
	}
	got, exists := snapVariant.Nodes["x/helper"]
	if !exists {
		t.Fatalf("expected x/helper backfilled from ForTest variant, got nodes: %+v", snapVariant.Nodes)
	}
	if got.Dir != "helper" || !reflect.DeepEqual(got.CodeFiles, []string{"helper/data.txt", "helper/helper.go"}) {
		t.Fatalf("backfilled node mismatch: %+v", got)
	}
	if !reflect.DeepEqual(got.Imports, []string{"x/pkg"}) || !reflect.DeepEqual(got.Deps, []string{"x/pkg"}) {
		t.Fatalf("backfilled node edges mismatch: %+v", got)
	}

	// When the plain node IS present (full `./...` list), plain wins with no overlap error.
	withPlain := append([]GoImpactPackage{
		{
			ImportPath: "x/helper", Dir: dir("helper"), Name: "helper",
			GoFiles: []string{"helper.go"}, EmbedFiles: []string{"data.txt"},
			Imports: []string{"x/pkg"}, Deps: []string{"x/pkg"}, Module: &GoImpactModule{Main: true},
		},
	}, variantOnly...)
	snapPlain, reason, ok := BuildGoGraphSnapshot(root, withPlain)
	if !ok {
		t.Fatalf("unexpected error with plain node: %s", reason)
	}
	if !reflect.DeepEqual(snapVariant.Nodes["x/helper"], snapPlain.Nodes["x/helper"]) {
		t.Fatalf("variant backfill differs from plain node:\nvariant=%+v\nplain=%+v",
			snapVariant.Nodes["x/helper"], snapPlain.Nodes["x/helper"])
	}
}

func TestBuildGoGraphSnapshotIsolatesSelfTestImportsFromProdEdges(t *testing.T) {
	root := t.TempDir()
	dir := func(name string) string { return filepath.Join(root, name) }
	pkgs := []GoImpactPackage{
		{
			ImportPath: "x/dep", Dir: dir("dep"), Name: "dep",
			GoFiles: []string{"dep.go"}, Imports: []string{"fmt"}, Deps: []string{"fmt"},
			Module: &GoImpactModule{Main: true},
		},
		{
			ImportPath: "x/dep [x/dep.test]", ForTest: "x/dep", Dir: dir("dep"), Name: "dep",
			GoFiles: []string{"dep.go", "dep_test.go"}, TestGoFiles: []string{"dep_test.go"},
			Imports: []string{"fmt", "x/onlytest"}, Deps: []string{"fmt", "x/onlytest"},
			TestImports: []string{"x/onlytest"},
			Module:      &GoImpactModule{Main: true},
		},
	}
	snap, reason, ok := BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatalf("unexpected error: %s", reason)
	}
	dep := snap.Nodes["x/dep"]
	if !reflect.DeepEqual(dep.Imports, []string{"fmt"}) || !reflect.DeepEqual(dep.Deps, []string{"fmt"}) {
		t.Fatalf("self-test imports polluted production edges: imports=%v deps=%v", dep.Imports, dep.Deps)
	}
	if !reflect.DeepEqual(dep.TestImports, []string{"fmt", "x/onlytest"}) {
		t.Fatalf("expected x/onlytest preserved in TestImports, got %v", dep.TestImports)
	}
}
