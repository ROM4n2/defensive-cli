package receipt

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestViewToJSONStatusesAndScopes(t *testing.T) {
	tree := strings.Repeat("a", 40)
	other := strings.Repeat("b", 40)
	head := strings.Repeat("c", 40)
	base := strings.Repeat("d", 40)
	ts := "2026-12-30T00:00:00Z"

	t.Run("no_evidence", func(t *testing.T) {
		v := Describe(ViewInput{Worktree: "repo", Head: head, CurrentTree: tree, CurrentTreeKnown: true})
		j := v.ToJSON()
		if j.SchemaVersion != 1 || !j.ReadOnly || j.HasReceipt || !j.TreeChecked {
			t.Fatalf("unexpected header: %+v", j)
		}
		if j.Status != "no_evidence" || j.Scope != "unknown" || j.Source != "unknown" {
			t.Fatalf("unexpected classification: %+v", j)
		}
		if j.StopEvidence.Status != "no_evidence" || j.StopEvidence.MatchesCurrentTree || j.StopEvidence.IsStopPass {
			t.Fatalf("unexpected stop_evidence: %+v", j.StopEvidence)
		}
		if j.Acceptance.Status != "not_recorded" || j.Acceptance.Verified {
			t.Fatalf("unexpected acceptance: %+v", j.Acceptance)
		}
		if j.ImpactSummary != nil {
			t.Fatalf("expected nil impact_summary, got %+v", j.ImpactSummary)
		}
	})

	t.Run("current full redacts raw commands", func(t *testing.T) {
		secretArg := "synthetic-secret-token-value"
		v := Describe(ViewInput{
			HasReceipt:       true,
			TreeHash:         tree,
			Target:           "all",
			VerifiedAt:       ts,
			CurrentTree:      tree,
			CurrentTreeKnown: true,
			Worktree:         "repo",
			Head:             head,
			ConfigCommand:    []string{"go", "test", "./...", "-run", secretArg},
			RecordedCommand:  []string{"go", "test", "./...", "-run", secretArg},
			Runner:           "go",
			Source:           ProvenanceExecuted,
			CLIEvents: []CLIEventSummary{
				{Timestamp: ts, Kind: "impact_fallback", Command: "run", Version: "5.4.0", Detail: "fallback"},
				{Timestamp: ts, Kind: "slow_check", Command: "check", Version: "5.4.0", Detail: "slow"},
			},
		})
		raw, err := v.RenderJSON()
		if err != nil {
			t.Fatalf("RenderJSON: %v", err)
		}
		if strings.Contains(raw, secretArg) || strings.Contains(raw, "go test") {
			t.Fatalf("RenderJSON leaked raw command argv:\n%s", raw)
		}
		var parsed JSONView
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, raw)
		}
		if !parsed.TreeChecked || parsed.Status != "current" || parsed.Scope != "full" || parsed.ScopeLabel != "all" {
			t.Fatalf("unexpected standing: %+v", parsed)
		}
		if parsed.CommandStatus != "recorded" || !parsed.ConfigCommandConfigured {
			t.Fatalf("unexpected command status: %+v", parsed)
		}
		if parsed.StopEvidence.Status != "matches" || !parsed.StopEvidence.MatchesCurrentTree || parsed.StopEvidence.IsStopPass {
			t.Fatalf("unexpected stop_evidence: %+v", parsed.StopEvidence)
		}
		if parsed.Acceptance.Status != "none" || parsed.Acceptance.Verified {
			t.Fatalf("unexpected acceptance: %+v", parsed.Acceptance)
		}
		if parsed.CLINoticesCount != 2 {
			t.Fatalf("want cli_notices_count=2, got %d", parsed.CLINoticesCount)
		}
	})

	t.Run("expired impact redacts unit and trigger names", func(t *testing.T) {
		v := Describe(ViewInput{
			HasReceipt:       true,
			TreeHash:         tree,
			Target:           "impact:2/10",
			VerifiedAt:       ts,
			CurrentTree:      other,
			CurrentTreeKnown: true,
			Worktree:         "repo",
			Head:             head,
			Source:           ProvenanceMixed,
			Runner:           "go",
			BaselineTree:     base,
			ImpactSummary: &ImpactSummary{
				Ran:      2,
				Reused:   8,
				Total:    10,
				Units:    []string{"internal/private-unit-a", "internal/private-unit-b"},
				Triggers: []string{"secret-trigger-name"},
			},
		})
		raw, err := v.RenderJSON()
		if err != nil {
			t.Fatalf("RenderJSON: %v", err)
		}
		for _, forbidden := range []string{"private-unit-a", "private-unit-b", "secret-trigger-name"} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("RenderJSON leaked %q:\n%s", forbidden, raw)
			}
		}
		j := v.ToJSON()
		if !j.TreeChecked || j.Status != "expired" || j.Scope != "impact" || j.ScopeLabel != "impact:2/10" || j.Source != "mixed" {
			t.Fatalf("unexpected impact view: %+v", j)
		}
		if j.StopEvidence.Status != "expired" || j.StopEvidence.MatchesCurrentTree || j.StopEvidence.IsStopPass {
			t.Fatalf("unexpected stop_evidence: %+v", j.StopEvidence)
		}
		if j.ImpactSummary == nil || j.ImpactSummary.Ran != 2 || j.ImpactSummary.Reused != 8 || j.ImpactSummary.Total != 10 || j.ImpactSummary.UnitsCount != 2 || j.ImpactSummary.TriggersCount != 1 {
			t.Fatalf("unexpected impact_summary: %+v", j.ImpactSummary)
		}
	})

	t.Run("unknown tree hash", func(t *testing.T) {
		v := Describe(ViewInput{
			HasReceipt:       true,
			TreeHash:         tree,
			Target:           "all",
			VerifiedAt:       ts,
			CurrentTreeKnown: false,
		})
		j := v.ToJSON()
		if j.TreeChecked || j.Status != "unknown" || j.StopEvidence.Status != "unknown" || j.StopEvidence.MatchesCurrentTree || j.Acceptance.Status != "unknown" {
			t.Fatalf("unexpected unknown view: %+v", j)
		}
	})

	t.Run("no_tree preserves metadata and stays fail-closed", func(t *testing.T) {
		noEv := Describe(ViewInput{Worktree: "repo", Head: head, TreeSkipped: true})
		noEvJSON := noEv.ToJSON()
		if noEvJSON.Status != "no_evidence" || noEvJSON.Tree != "" || noEvJSON.TreeChecked {
			t.Fatalf("unexpected no_evidence --no-tree JSON: %+v", noEvJSON)
		}

		full := Describe(ViewInput{
			HasReceipt:      true,
			TreeHash:        tree,
			Target:          "all",
			VerifiedAt:      ts,
			TreeSkipped:     true,
			Worktree:        "repo",
			Head:            head,
			RecordedCommand: []string{"go", "test", "./..."},
			Runner:          "go",
			Source:          ProvenanceExecuted,
		})
		fullJSON := full.ToJSON()
		if fullJSON.Status != "unknown" || fullJSON.Tree != "" || fullJSON.TreeChecked || fullJSON.ReceiptTree != tree[:10] {
			t.Fatalf("unexpected full --no-tree JSON header: %+v", fullJSON)
		}
		if fullJSON.Scope != "full" || fullJSON.CommandStatus != "recorded" {
			t.Fatalf("unexpected full --no-tree metadata: %+v", fullJSON)
		}
		if fullJSON.StopEvidence.Status != "unknown" || fullJSON.StopEvidence.MatchesCurrentTree || fullJSON.StopEvidence.IsStopPass || !strings.Contains(fullJSON.StopEvidence.Note, "--no-tree") {
			t.Fatalf("unexpected full --no-tree stop_evidence: %+v", fullJSON.StopEvidence)
		}
		if fullJSON.Acceptance.Status != "none" || fullJSON.Acceptance.Verified {
			t.Fatalf("unexpected full --no-tree acceptance: %+v", fullJSON.Acceptance)
		}
		if got := full.RenderText(); !strings.Contains(got, "not checked (--no-tree)") {
			t.Fatalf("RenderText missing --no-tree marker:\n%s", got)
		}
		if got := full.RenderMarkdown(); !strings.Contains(got, "not checked (--no-tree)") {
			t.Fatalf("RenderMarkdown missing --no-tree marker:\n%s", got)
		}

		acc := Describe(ViewInput{
			HasReceipt:           true,
			TreeHash:             tree,
			Target:               "acceptance",
			VerifiedAt:           ts,
			TreeSkipped:          true,
			AcceptanceCommand:    []string{"go", "test", "-tags=acc", "./..."},
			AcceptanceKeyMatches: true,
		}).ToJSON()
		if acc.Status != "unknown" || acc.TreeChecked || acc.CommandStatus != "verified_by_acceptance_key" || acc.Acceptance.Status != "verified" || !acc.Acceptance.Verified || acc.StopEvidence.MatchesCurrentTree {
			t.Fatalf("unexpected acceptance --no-tree JSON: %+v", acc)
		}

		badHash := Describe(ViewInput{
			HasReceipt:      true,
			TreeHash:        "not-a-sha",
			Target:          "all",
			VerifiedAt:      ts,
			TreeSkipped:     true,
			RecordedCommand: []string{"go", "test", "./..."},
		}).ToJSON()
		if badHash.Status != "unknown" || badHash.TreeChecked || badHash.CommandStatus != "unknown" || badHash.Acceptance.Status != "unknown" {
			t.Fatalf("unexpected corrupt hash --no-tree JSON: %+v", badHash)
		}
	})

	t.Run("scoped and acceptance variants", func(t *testing.T) {
		scoped := Describe(ViewInput{
			HasReceipt: true, TreeHash: tree, Target: "scoped:unit", VerifiedAt: ts,
			CurrentTree: tree, CurrentTreeKnown: true,
		}).ToJSON()
		if scoped.Scope != "scoped" || scoped.ScopeLabel != "scoped:unit" {
			t.Fatalf("unexpected scoped view: %+v", scoped)
		}

		accOK := Describe(ViewInput{
			HasReceipt: true, TreeHash: tree, Target: "acceptance", VerifiedAt: ts,
			CurrentTree: tree, CurrentTreeKnown: true,
			AcceptanceCommand: []string{"go", "test", "-tags=acc", "./..."}, AcceptanceKeyMatches: true,
		}).ToJSON()
		if accOK.Scope != "acceptance" || accOK.CommandStatus != "verified_by_acceptance_key" || accOK.Acceptance.Status != "verified" || !accOK.Acceptance.Verified {
			t.Fatalf("unexpected acceptance verified view: %+v", accOK)
		}

		accBad := Describe(ViewInput{
			HasReceipt: true, TreeHash: tree, Target: "acceptance", VerifiedAt: ts,
			CurrentTree: tree, CurrentTreeKnown: true,
			AcceptanceCommand: []string{"go", "test", "./..."}, AcceptanceKeyMatches: false,
		}).ToJSON()
		if accBad.Scope != "acceptance" || accBad.Acceptance.Status != "mismatch" || accBad.Acceptance.Verified {
			t.Fatalf("unexpected acceptance mismatch view: %+v", accBad)
		}

		unknownScope := Describe(ViewInput{
			HasReceipt: true, TreeHash: tree, Target: "legacy-weird", VerifiedAt: ts,
			CurrentTree: tree, CurrentTreeKnown: true,
		}).ToJSON()
		if unknownScope.Scope != "unknown" || unknownScope.ScopeLabel != "unknown" {
			t.Fatalf("unexpected unknown scope view: %+v", unknownScope)
		}
	})

	t.Run("skipped_modules rendered and sanitized across formats", func(t *testing.T) {
		privatePath := strings.Join([]string{"", "home", "alice", "secret-mod"}, "/")
		v := Describe(ViewInput{
			HasReceipt:       true,
			TreeHash:         tree,
			Target:           "all",
			VerifiedAt:       ts,
			CurrentTree:      tree,
			CurrentTreeKnown: true,
			Worktree:         "repo",
			Head:             head,
			Runner:           "go",
			Source:           ProvenanceExecuted,
			SkippedModules: []SkippedModule{
				{Path: "desktop-native", Reason: "requires windows (host=linux/amd64)"},
				{Path: privatePath, Reason: "bad\nreason"},
			},
		})
		text := v.RenderText()
		for _, want := range []string{"skipped_modules=2", "skipped_modules: desktop-native (requires windows (host=linux/amd64)), <absolute-path> (bad reason)"} {
			if !strings.Contains(text, want) {
				t.Errorf("RenderText missing %q:\n%s", want, text)
			}
		}
		md := v.RenderMarkdown()
		if !strings.Contains(md, "| skipped modules |") || !strings.Contains(md, "desktop-native") || strings.Contains(md, privatePath) {
			t.Errorf("RenderMarkdown unexpected:\n%s", md)
		}
		j := v.ToJSON()
		if len(j.SkippedModules) != 2 || j.SkippedModules[0].Path != "desktop-native" || j.SkippedModules[1].Path != "<absolute-path>" || j.SkippedModules[1].Reason != "bad reason" {
			t.Errorf("ToJSON skipped_modules = %+v", j.SkippedModules)
		}
		raw, err := v.RenderJSON()
		if err != nil || strings.Contains(raw, privatePath) {
			t.Errorf("RenderJSON err=%v raw=%s", err, raw)
		}
	})
}
