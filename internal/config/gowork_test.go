package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHasValidGoWorkAndDetectRootlessWorkspace(t *testing.T) {
	t.Setenv("GOWORK", "")
	root := inspectFixture(t, map[string]string{
		"go.work":     "go 1.24\n\nuse (\n\t./modA\n\t./modB\n)\n",
		"modA/go.mod": "module example.com/modA\n\ngo 1.24\n",
		"modB/go.mod": "module example.com/modB\n\ngo 1.24\n",
	})
	if !HasValidGoWork(root) {
		t.Fatal("expected valid rootless go.work")
	}
	if !HasGoProjectRoot(root) {
		t.Fatal("expected HasGoProjectRoot true for rootless go.work")
	}
	if !HasRootMarker(root) {
		t.Fatal("expected HasRootMarker true for go.work")
	}
	if got := DetectTestCommand(root); !slices.Equal(got, []string{"go", "test", "./..."}) {
		t.Fatalf("DetectTestCommand = %v, want go test ./...", got)
	}
	facts, err := InspectRoot(root)
	if err != nil || len(facts.Projects) != 1 || facts.Projects[0].Engine != "Go" || !slices.Equal(facts.Projects[0].Command, []string{"go", "test", "./..."}) {
		t.Fatalf("InspectRoot = %+v, err=%v", facts, err)
	}

	// GOWORK=off disables workspace mode for rootless go.work.
	t.Setenv("GOWORK", "off")
	if HasValidGoWork(root) {
		t.Fatal("expected HasValidGoWork false when GOWORK=off")
	}
	if HasGoProjectRoot(root) {
		t.Fatal("expected HasGoProjectRoot false for rootless go.work when GOWORK=off")
	}
	if got := DetectTestCommand(root); slices.Equal(got, []string{"go", "test", "./..."}) {
		t.Fatalf("expected non-Go command when GOWORK=off, got %v", got)
	}
	factsOff, err := InspectRoot(root)
	if err != nil || len(factsOff.Projects) != 0 {
		t.Fatalf("expected no Go project when GOWORK=off, got %+v err=%v", factsOff, err)
	}

	// Exact resolved <root>/go.work is treated as auto (active workspace).
	t.Setenv("GOWORK", filepath.Join(root, "go.work"))
	mode, reason := GoWorkEnvState(root)
	if mode != GoWorkModeAuto || reason != "" {
		t.Fatalf("exact GOWORK = (%v, %q), want (auto, \"\")", mode, reason)
	}
	if !HasValidGoWork(root) {
		t.Fatal("expected HasValidGoWork true for exact root go.work")
	}

	// Custom GOWORK reports GoWorkModeCustom while keeping Go detection active
	// so run fails closed to full suite with the exact reason.
	otherWork := filepath.Join(t.TempDir(), "other.work")
	if err := os.WriteFile(otherWork, []byte("go 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", otherWork)
	mode, reason = GoWorkEnvState(root)
	if mode != GoWorkModeCustom || reason != CustomGoWorkEnvReason {
		t.Fatalf("custom GOWORK = (%v, %q), want (custom, %q)", mode, reason, CustomGoWorkEnvReason)
	}
	if !HasValidGoWork(root) {
		t.Fatal("expected rootless go.work still recognized as Go under custom GOWORK")
	}
}

func TestHasValidGoWorkRejectsInvalidOrEmptyWorkspaces(t *testing.T) {
	t.Setenv("GOWORK", "")
	// No in-repo go.mod.
	noMod := inspectFixture(t, map[string]string{
		"go.work": "go 1.24\nuse ../outside\n",
	})
	if HasValidGoWork(noMod) || HasGoProjectRoot(noMod) {
		t.Fatal("go.work without in-repo go.mod must not be valid")
	}
	// Malformed / comment-only go.work.
	commentOnly := inspectFixture(t, map[string]string{
		"go.work":     "// nothing here\n",
		"modA/go.mod": "module example.com/modA\n",
	})
	if HasValidGoWork(commentOnly) {
		t.Fatal("comment-only go.work must not be valid")
	}
	// Oversized go.work.
	oversized := inspectFixture(t, map[string]string{
		"go.work":     "go 1.24\n" + strings.Repeat("// x\n", MaxGoModScanBytes/4),
		"modA/go.mod": "module example.com/modA\n",
	})
	if HasValidGoWork(oversized) {
		t.Fatal("oversized go.work must not be valid")
	}
	// Symlinked go.work pointing outside root.
	symRoot := inspectFixture(t, map[string]string{
		"modA/go.mod": "module example.com/modA\n",
	})
	extWork := filepath.Join(t.TempDir(), "go.work")
	if err := os.WriteFile(extWork, []byte("go 1.24\nuse ./modA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extWork, filepath.Join(symRoot, "go.work")); err == nil {
		if HasValidGoWork(symRoot) {
			t.Fatal("symlinked go.work must not be valid")
		}
	}
}
