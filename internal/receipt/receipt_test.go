package receipt

import "testing"

func TestAcceptanceKeyMatchesOracleVectors(t *testing.T) {
	cases := []struct {
		tree    string
		command []string
		want    string
	}{
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", []string{"pytest", "-q"}, "a62da0dbd9104b7859475495a570775ff75999bb9b5b9e39b4d1293ca3d364aa"},
		{"t", []string{"pytest", "tests/目录.py", `a"b`}, "66f6ff0f3d85dc1155707bf5ea67acad37081602ff8416f75a3f004d8ada073b"},
		{"", nil, "aa5598c670c7f9c9ab8594d942390dad96b52631bfb78d060476b9a719365947"},
	}
	for _, item := range cases {
		if got := AcceptanceKey(item.tree, item.command); got != item.want {
			t.Errorf("AcceptanceKey(%q, %v) = %s, want %s", item.tree, item.command, got, item.want)
		}
	}
}

func TestDecideIssuanceConditions(t *testing.T) {
	if got := Decide(1, "pytest collected nothing", false, "a", "a"); got.Kind != VerdictZeroCases || got.EmptyReason == "" {
		t.Fatalf("empty reason must win over exit code: %+v", got)
	}
	if got := Decide(1, "", false, "a", "a"); got.Kind != VerdictTestFailure {
		t.Fatalf("nonzero exit must fail: %+v", got)
	}
	if got := Decide(0, "", false, "a", "b"); got.Kind != VerdictTreeChanged {
		t.Fatalf("tree change must block before signing: %+v", got)
	}
	if got := Decide(0, "", true, "a", "a"); got.Kind != VerdictTargetedPass {
		t.Fatalf("targeted pass must not sign: %+v", got)
	}
	if got := Decide(0, "", false, "a", "a"); got.Kind != VerdictRecordPass {
		t.Fatalf("full pass on unchanged tree must sign: %+v", got)
	}
}

func TestNewPassPreservesOrReplacesAcceptanceKey(t *testing.T) {
	proof := NewPass("tree", "all", "2026-01-01T00:00:00+00:00", "", "previous-key")
	if proof.AcceptanceKey != "previous-key" || proof.FailCount != 0 {
		t.Fatalf("previous acceptance key must be preserved: %+v", proof)
	}
	proof = NewPass("tree", "acceptance", "2026-01-01T00:00:00+00:00", "new-key", "old-key")
	if proof.AcceptanceKey != "new-key" || proof.Target != "acceptance" || proof.FailCount != 0 {
		t.Fatalf("explicit acceptance key must win: %+v", proof)
	}
	if !Matches(proof, "tree") || Matches(proof, "other") {
		t.Fatalf("evidence matching is tree-hash equality: %+v", proof)
	}
}

func TestNewPassFromEvidenceClonesCommandAndSummary(t *testing.T) {
	cmd := []string{"go", "test", "./..."}
	summary := &ImpactSummary{Ran: 1, Reused: 2, Total: 3, Units: []string{"pkg/a"}, Triggers: []string{"e2e"}}
	proof := NewPassFromEvidence(PassEvidence{
		TreeHash:           "t1",
		Target:             "all",
		VerifiedAt:         "2026-12-29T00:00:00Z",
		PreviousAcceptance: "prev",
		Source:             ProvenanceExecuted,
		Runner:             "go",
		Command:            cmd,
		BaselineTree:       "b1",
		ImpactSummary:      summary,
	})
	cmd[0] = "mutated"
	summary.Units[0] = "mutated"
	if proof.Source != ProvenanceExecuted || proof.Runner != "go" || proof.AcceptanceKey != "prev" || proof.FailCount != 0 {
		t.Fatalf("unexpected proof: %+v", proof)
	}
	if len(proof.Command) != 3 || proof.Command[0] != "go" {
		t.Fatalf("command not cloned: %+v", proof.Command)
	}
	if proof.ImpactSummary == nil || proof.ImpactSummary.Units[0] != "pkg/a" {
		t.Fatalf("summary not cloned: %+v", proof.ImpactSummary)
	}
}
