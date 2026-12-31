package run

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestInspectImpactSurfacesChangedEnvKeyNamesWithoutLeaks(t *testing.T) {
	clearImpactTestCIEnv(t)
	const secretKey = "DFS_INSPECT_DRIFT_KEY_148"
	const removedKey = "DFS_INSPECT_REMOVED_KEY_148"
	const initialVal = "initial-secret-val-148"
	const rotatedVal = "rotated-secret-val-148"
	const removedVal = "removed-secret-val-148"
	t.Setenv(secretKey, initialVal)
	t.Setenv(removedKey, removedVal)

	repo := initMultiModuleImpactRepo(t)
	gd := impactGitDir(t, repo)

	if res := Run(Options{Context: context.Background(), ExplicitCwd: repo}); res.ExitCode != 0 {
		t.Fatalf("initial run failed: exit=%d reason=%q tail=%s", res.ExitCode, res.Reason, res.Tail)
	}

	// Persisted baseline must never contain raw env key names or values.
	basePath := storage.ImpactBaselinePath(gd)
	rawBase, err := os.ReadFile(basePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{secretKey, removedKey, initialVal, removedVal} {
		if strings.Contains(string(rawBase), s) {
			t.Fatalf("baseline JSON leaked %q", s)
		}
	}

	// Mutate one key and remove another.
	t.Setenv(secretKey, rotatedVal)
	if err := os.Unsetenv(removedKey); err != nil {
		t.Fatal(err)
	}
	// Clear full-pass LRU cache so inspect reaches baseline fingerprint comparison.
	if err := storage.DiscardUnitCache(storage.UnitCachePath(gd)); err != nil {
		t.Fatal(err)
	}

	resJSON := InspectImpactJSON(Options{ExplicitCwd: repo})
	drift := decodeImpactJSON(t, resJSON)
	if drift.Decision != "fallback" {
		t.Fatalf("expected fallback, got %+v", drift)
	}
	if len(drift.ChangedEnvKeys) != 1 || drift.ChangedEnvKeys[0] != secretKey {
		t.Fatalf("changed_env_keys = %v, want [%s]", drift.ChangedEnvKeys, secretKey)
	}
	if drift.RemovedEnvKeysCount != 1 {
		t.Fatalf("removed_env_keys_count = %d, want 1", drift.RemovedEnvKeysCount)
	}
	if strings.Contains(drift.FallbackReason, secretKey) || strings.Contains(drift.FallbackReason, removedKey) {
		t.Fatalf("fallback_reason leaked key name: %q", drift.FallbackReason)
	}
	for _, forbidden := range []string{initialVal, rotatedVal, removedVal, removedKey} {
		if strings.Contains(resJSON.JSON, forbidden) {
			t.Fatalf("inspect JSON leaked %q: %s", forbidden, resJSON.JSON)
		}
	}

	resText := InspectImpact(Options{ExplicitCwd: repo})
	joinedText := strings.Join(resText.Lines, "\n")
	if resText.ExitCode != 0 ||
		!strings.Contains(joinedText, "Changed env keys: "+secretKey+" (values omitted)") ||
		!strings.Contains(joinedText, "Removed env keys: 1") ||
		!strings.Contains(joinedText, "Hint: session-scoped keys") {
		t.Fatalf("unexpected text output:\n%s", joinedText)
	}
	for _, forbidden := range []string{initialVal, rotatedVal, removedVal, removedKey} {
		if strings.Contains(joinedText, forbidden) {
			t.Fatalf("inspect text leaked %q:\n%s", forbidden, joinedText)
		}
	}

	// Trigger a fallback Run and confirm neither events nor stats persist raw key names or values.
	if res := Run(Options{Context: context.Background(), ExplicitCwd: repo}); res.ExitCode != 0 {
		t.Fatalf("fallback run failed: exit=%d reason=%q tail=%s", res.ExitCode, res.Reason, res.Tail)
	}
	for _, p := range []string{storage.CLIEventsPath(gd), storage.RunStatsPath(gd)} {
		body, readErr := os.ReadFile(p)
		if readErr != nil {
			continue
		}
		for _, forbidden := range []string{secretKey, removedKey, initialVal, rotatedVal, removedVal} {
			if strings.Contains(string(body), forbidden) {
				t.Fatalf("%s leaked %q", p, forbidden)
			}
		}
	}

	// Legacy baseline without env_key_digests returns empty non-nil array.
	var rawMap map[string]any
	if err := json.Unmarshal(rawBase, &rawMap); err != nil {
		t.Fatal(err)
	}
	if parts, ok := rawMap["fingerprint_parts"].(map[string]any); ok {
		delete(parts, "env_key_digests")
	}
	rawMap["fingerprint"] = "legacy-no-digests"
	legacyBytes, err := json.Marshal(rawMap)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(basePath, legacyBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := storage.DiscardUnitCache(storage.UnitCachePath(gd)); err != nil {
		t.Fatal(err)
	}
	legacyJSON := InspectImpactJSON(Options{ExplicitCwd: repo})
	legacy := decodeImpactJSON(t, legacyJSON)
	if legacy.ChangedEnvKeys == nil || len(legacy.ChangedEnvKeys) != 0 || legacy.RemovedEnvKeysCount != 0 {
		t.Fatalf("expected empty non-nil changed_env_keys for legacy baseline, got %+v", legacy)
	}
	if !strings.Contains(legacyJSON.JSON, `"changed_env_keys": []`) {
		t.Fatalf("JSON must emit non-null changed_env_keys array: %s", legacyJSON.JSON)
	}
}
