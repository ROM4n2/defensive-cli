package reuse

import (
	"reflect"
	"strings"
	"testing"
)

func TestComputeEnvKeyDigestsEmptyAndNoLeak(t *testing.T) {
	d, n := ComputeEnvKeyDigests(nil)
	if d != nil || n != nil {
		t.Fatalf("expected nil maps for empty env, got d=%v n=%v", d, n)
	}
	secretKey := "MY_ULTRA_SECRET_TOKEN_KEY"
	secretVal := "my-ultra-secret-token-value-999"
	digests, names := ComputeEnvKeyDigests([]string{secretKey + "=" + secretVal, "=D:=D:\\work"})
	if len(digests) != 2 || len(names) != 2 {
		t.Fatalf("expected 2 entries, got digests=%v names=%v", digests, names)
	}
	for dk, dv := range digests {
		if len(dk) != envDigestHexLen || len(dv) != envDigestHexLen {
			t.Fatalf("unexpected digest length: dk=%q dv=%q", dk, dv)
		}
		if strings.Contains(dk, secretKey) || strings.Contains(dk, secretVal) ||
			strings.Contains(dv, secretKey) || strings.Contains(dv, secretVal) {
			t.Fatalf("digest leaked raw key or value: dk=%q dv=%q", dk, dv)
		}
	}
}

func TestChangedEnvKeyNames(t *testing.T) {
	oldEnv := []string{
		"KEEP=1",
		"CHANGED_Z=old",
		"CHANGED_A=old",
		"REMOVED_ONE=gone",
		"REMOVED_TWO=gone",
	}
	curEnv := []string{
		"KEEP=1",
		"CHANGED_Z=new",
		"CHANGED_A=new",
		"ADDED_M=fresh",
	}
	oldDigests, oldNames := ComputeEnvKeyDigests(oldEnv)
	curDigests, curNames := ComputeEnvKeyDigests(curEnv)

	oldParts := FingerprintParts{EnvKeyDigests: oldDigests, EnvKeyNames: oldNames}
	curParts := FingerprintParts{EnvKeyDigests: curDigests, EnvKeyNames: curNames}

	changed, removed, ok := ChangedEnvKeyNames(oldParts, curParts)
	if !ok {
		t.Fatal("expected ok=true")
	}
	wantChanged := []string{"ADDED_M", "CHANGED_A", "CHANGED_Z"}
	if !reflect.DeepEqual(changed, wantChanged) {
		t.Fatalf("changed = %v, want %v", changed, wantChanged)
	}
	if removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}

	// Legacy baseline without digests returns ok=false.
	if c, r, ok := ChangedEnvKeyNames(FingerprintParts{}, curParts); ok || c != nil || r != 0 {
		t.Fatalf("expected legacy baseline ok=false, got c=%v r=%d ok=%v", c, r, ok)
	}
	if c, r, ok := ChangedEnvKeyNames(oldParts, FingerprintParts{}); ok || c != nil || r != 0 {
		t.Fatalf("expected empty cur ok=false, got c=%v r=%d ok=%v", c, r, ok)
	}
}

func TestGoFingerprintWithOptionsPopulatesEnvKeyDigestsAndNames(t *testing.T) {
	env := []string{"FOO=1", "BAR=2"}
	fp, parts := GoFingerprintWithOptions(
		[]Candidate{{Argv: []string{"go", "test", "./..."}, Label: "all"}},
		map[string]string{"go": "1.24"},
		env,
		EnvPolicyOptions{Allowlist: []string{"FOO"}, AllowlistSet: true},
	)
	if fp == "" {
		t.Fatal("expected non-empty fingerprint")
	}
	if len(parts.EnvKeyDigests) != 1 || len(parts.EnvKeyNames) != 1 {
		t.Fatalf("allowlist should digest only declared key, got digests=%v names=%v", parts.EnvKeyDigests, parts.EnvKeyNames)
	}
	for _, name := range parts.EnvKeyNames {
		if name != "FOO" {
			t.Fatalf("unexpected key name %q (want FOO)", name)
		}
	}
}
