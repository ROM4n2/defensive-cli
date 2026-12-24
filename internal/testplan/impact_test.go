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
