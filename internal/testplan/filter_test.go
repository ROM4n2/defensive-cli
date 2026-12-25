package testplan

import (
	"reflect"
	"testing"
)

func TestBuildPlanWithFilterForcesNonReceiptAndSkipsFastAndDerived(t *testing.T) {
	root := t.TempDir()
	seedGoRepo(t, root, false)
	allTarget := "./..."
	plan, err := BuildPlan(BuildRequest{
		Root:        root,
		TestCommand: []string{"go", "test", "./..."},
		EngineName:  "go",
		Target:      &allTarget,
		Filter:      "TestFoo",
	})
	if err != nil {
		t.Fatalf("BuildPlan failed: %v", err)
	}
	if plan.RecordReceipt {
		t.Fatalf("filtered ./... must never record receipt: %+v", plan)
	}
	if plan.Label != "./... (--filter TestFoo)" {
		t.Fatalf("label = %q, want %q", plan.Label, "./... (--filter TestFoo)")
	}

	// Filter ignores FastCommand and keeps TestCommand.
	planFast, err := BuildPlan(BuildRequest{
		Root:        root,
		TestCommand: []string{"go", "test", "./..."},
		FastCommand: []string{"go", "test", "./internal/memory"},
		EngineName:  "go",
		Filter:      "TestFoo",
	})
	if err != nil {
		t.Fatalf("BuildPlan fast failed: %v", err)
	}
	if planFast.RecordReceipt || planFast.Label != "all (--filter TestFoo)" || !reflect.DeepEqual(planFast.Argv, []string{"go", "test", "./..."}) {
		t.Fatalf("filtered fast plan = %+v", planFast)
	}

	// Filter skips pytest ChangedTests derivation.
	pyRoot := t.TempDir()
	writeTestFile(t, pyRoot, "tests/test_x.py", "def test_x(): pass\n")
	planPy, err := BuildPlan(BuildRequest{
		Root:        pyRoot,
		TestCommand: []string{"pytest", "-q"},
		EngineName:  "pytest",
		Changed:     []Change{{Code: "M", Rel: "tests/test_x.py"}},
		FileExists:  func(string) bool { return true },
		Filter:      "test_bar",
	})
	if err != nil {
		t.Fatalf("BuildPlan pytest failed: %v", err)
	}
	if planPy.RecordReceipt || planPy.Label != "all (--filter test_bar)" || !reflect.DeepEqual(planPy.Argv, []string{"pytest", "-q"}) {
		t.Fatalf("filtered pytest plan = %+v", planPy)
	}
}
