package testplan

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPlatformMatches(t *testing.T) {
	if !PlatformMatches("windows", "windows", "amd64") {
		t.Fatal("windows should match windows/amd64")
	}
	if PlatformMatches("windows", "linux", "amd64") {
		t.Fatal("windows must not match linux/amd64")
	}
	if !PlatformMatches("darwin/arm64", "darwin", "arm64") {
		t.Fatal("darwin/arm64 should match darwin/arm64")
	}
	if PlatformMatches("darwin/arm64", "darwin", "amd64") {
		t.Fatal("darwin/arm64 must not match darwin/amd64")
	}
}

func TestFilterGoModules(t *testing.T) {
	root := t.TempDir()
	modWin := filepath.Join(root, "desktop-native")
	modMac := filepath.Join(root, "mac-helper")
	discovered := []string{root, modWin, modMac}

	t.Run("empty rules pass through", func(t *testing.T) {
		active, skipped, err := FilterGoModules(root, discovered, nil, "linux", "amd64")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(active, discovered) || len(skipped) != 0 {
			t.Fatalf("got active=%v skipped=%v", active, skipped)
		}
	})

	rules := []GoModuleConstraint{
		{Path: "desktop-native", Platforms: []string{"windows"}, Reason: "Windows-only native UI"},
		{Path: "mac-helper", Platforms: []string{"darwin/arm64"}},
	}

	t.Run("linux skips windows and darwin/arm64", func(t *testing.T) {
		active, skipped, err := FilterGoModules(root, discovered, rules, "linux", "amd64")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(active, []string{root}) {
			t.Fatalf("active = %v, want [%s]", active, root)
		}
		wantSkipped := []SkippedGoModule{
			{Path: "desktop-native", Reason: "Windows-only native UI; requires windows (host=linux/amd64)"},
			{Path: "mac-helper", Reason: "requires darwin/arm64 (host=linux/amd64)"},
		}
		if !reflect.DeepEqual(skipped, wantSkipped) {
			t.Fatalf("skipped = %+v, want %+v", skipped, wantSkipped)
		}
	})

	t.Run("windows keeps root and windows module", func(t *testing.T) {
		active, skipped, err := FilterGoModules(root, discovered, rules, "windows", "amd64")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(active, []string{root, modWin}) {
			t.Fatalf("active = %v", active)
		}
		if len(skipped) != 1 || skipped[0].Path != "mac-helper" {
			t.Fatalf("skipped = %+v", skipped)
		}
	})

	t.Run("darwin/arm64 vs darwin/amd64", func(t *testing.T) {
		activeArm, skippedArm, err := FilterGoModules(root, discovered, rules, "darwin", "arm64")
		if err != nil || !reflect.DeepEqual(activeArm, []string{root, modMac}) || len(skippedArm) != 1 {
			t.Fatalf("darwin/arm64 got active=%v skipped=%v err=%v", activeArm, skippedArm, err)
		}
		activeAmd, skippedAmd, err := FilterGoModules(root, discovered, rules, "darwin", "amd64")
		if err != nil || !reflect.DeepEqual(activeAmd, []string{root}) || len(skippedAmd) != 2 {
			t.Fatalf("darwin/amd64 got active=%v skipped=%v err=%v", activeAmd, skippedAmd, err)
		}
	})

	t.Run("root skipped while nested stays active", func(t *testing.T) {
		rootOnlyWin := []GoModuleConstraint{{Path: ".", Platforms: []string{"windows"}}}
		active, skipped, err := FilterGoModules(root, []string{root, modMac}, rootOnlyWin, "linux", "amd64")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(active, []string{modMac}) {
			t.Fatalf("active = %v, want [%s]", active, modMac)
		}
		if len(skipped) != 1 || skipped[0].Path != "." {
			t.Fatalf("skipped = %+v", skipped)
		}
	})

	t.Run("unmatched rule path fails closed", func(t *testing.T) {
		badRules := []GoModuleConstraint{{Path: "does-not-exist", Platforms: []string{"windows"}}}
		_, _, err := FilterGoModules(root, discovered, badRules, "linux", "amd64")
		var filterErr *GoModuleFilterError
		if !errors.As(err, &filterErr) || !strings.Contains(filterErr.Message, "does not match") {
			t.Fatalf("got err=%v, want GoModuleFilterError", err)
		}
	})

	t.Run("all modules skipped fails closed", func(t *testing.T) {
		allWin := []GoModuleConstraint{
			{Path: ".", Platforms: []string{"windows"}},
			{Path: "desktop-native", Platforms: []string{"windows"}},
		}
		_, _, err := FilterGoModules(root, []string{root, modWin}, allWin, "linux", "amd64")
		var filterErr *GoModuleFilterError
		if !errors.As(err, &filterErr) || !strings.Contains(filterErr.Message, "cannot verify zero modules") {
			t.Fatalf("got err=%v, want zero-module GoModuleFilterError", err)
		}
	})
}
