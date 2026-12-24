package testplan

import "testing"

func TestCacheableTriggerTargetRemainsTreeBoundWhenSelectedByOtherEdge(t *testing.T) {
	root := t.TempDir()
	pkgs := []GoImpactPackage{
		testGoPkg(root, "source", "x/source", withGoFiles("source.go"), withTestFiles("source_test.go")),
		testGoPkg(root, "target", "x/target", withGoFiles("target.go"), withTestFiles("target_test.go")),
		testGoPkg(root, "other", "x/other", withGoFiles("other.go"), withTestFiles("other_test.go")),
	}
	snap, reason, ok := BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatalf("build snapshot: %s", reason)
	}
	triggers := []ImpactTriggerRule{
		{Name: "declared-edge", Paths: []string{"source/**"}, Packages: []string{"./target"}, Cacheable: true},
	}
	for _, path := range []string{"source/source.go", "target/target.go"} {
		dec := SelectGoImpact(GoImpactInput{
			Changes:          []TreeChange{{Status: "M", Path: path}},
			ChangeOK:         true,
			OldGraph:         &snap,
			NewGraph:         &snap,
			MaxAffectedRatio: 1,
			Triggers:         triggers,
		})
		if dec.Fallback {
			t.Fatalf("unexpected fallback for %s: %s", path, dec.FallbackReason)
		}
		units := unitMap(dec.Units)
		if target := units["x/target"]; !target.Cacheable || !target.TreeBoundCache {
			t.Fatalf("trigger target needs tree binding even if independently selected: %+v", dec)
		}
		if source, present := units["x/source"]; present && (!source.Cacheable || source.TreeBoundCache) {
			t.Fatalf("native-only source must retain unit-level caching: %+v", source)
		}
	}
}
