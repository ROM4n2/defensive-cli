package receipt

import (
	"strings"
	"testing"
)

func TestViewDescribeAcceptanceFixtures(t *testing.T) {
	const current = "0123456789abcdef0123456789abcdef01234567"
	const old = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cases := []struct {
		name       string
		in         ViewInput
		wantScope  ViewScope
		wantStatus ViewStatus
		wantSource ViewSource
		contains   []string
		notContain []string
	}{
		{
			// Issue #45 case (a): a targeted pass writes no receipt, so
			// there is no full receipt to show — only no evidence.
			name: "targeted pass but no full receipt",
			in: ViewInput{
				HasReceipt: false, CurrentTree: current, CurrentTreeKnown: true,
				Worktree: "repo", ConfigCommand: []string{"go", "test", "./..."},
			},
			wantScope: ScopeUnknown, wantStatus: StatusNoEvidence, wantSource: SourceUnknown,
			contains: []string{"no evidence", "targeted pass writes no receipt"},
		},
		{
			// Issue #45 case (b): full receipt for the current tree.
			name: "current tree full pass",
			in: ViewInput{
				HasReceipt: true, TreeHash: current, Target: "all",
				VerifiedAt:  "2026-12-24T00:00:00+00:00",
				CurrentTree: current, CurrentTreeKnown: true,
				Worktree: "repo", Runner: "go", Source: ProvenanceExecuted,
				RecordedCommand: []string{"go", "test", "./..."},
				ConfigCommand:   []string{"go", "test", "./..."},
			},
			wantScope: ScopeFull, wantStatus: StatusCurrent, wantSource: SourceExecuted,
			contains:   []string{"receipt: current (scope=all, runner=go, source=executed)", "command: go test ./...", "acceptance: none"},
			notContain: []string{"unknown", "Flow"},
		},
		{
			// Issue #45 case (c): receipt recorded for an older tree.
			name: "tree changed after expiry",
			in: ViewInput{
				HasReceipt: true, TreeHash: old, Target: "all",
				VerifiedAt:  "2026-12-23T00:00:00+00:00",
				CurrentTree: current, CurrentTreeKnown: true,
				Worktree: "repo", ConfigCommand: []string{"go", "test", "./..."},
			},
			wantScope: ScopeFull, wantStatus: StatusExpired, wantSource: SourceUnknown,
			contains: []string{"receipt: expired", "receipt_tree: " + old[:10], "worktree changed after"},
		},
		{
			// A fresh cacheable execution and a cache reuse have identical stored data.
			name: "matching cache is not proof of reuse",
			in: ViewInput{
				HasReceipt: true, TreeHash: current, Target: "all",
				VerifiedAt:  "2026-12-23T00:00:00+00:00",
				CurrentTree: current, CurrentTreeKnown: true,
				Worktree: "repo", ConfigCommand: []string{"go", "test", "./..."},
				HasLastPass: true, LastPassTree: current, LastPassVerifiedAt: "2026-12-23T00:00:00+00:00",
			},
			wantScope: ScopeFull, wantStatus: StatusCurrent, wantSource: SourceUnknown,
			contains:   []string{"source=unknown", "matching last-pass metadata"},
			notContain: []string{"source=reused", "source=executed"},
		},
		{
			// Issue #45 case (e): no receipt file at all.
			name: "no receipt",
			in: ViewInput{
				HasReceipt: false, CurrentTree: current, CurrentTreeKnown: true,
				Worktree: "repo",
			},
			wantScope: ScopeUnknown, wantStatus: StatusNoEvidence, wantSource: SourceUnknown,
			contains: []string{"no evidence", "no receipt exists"},
		},
		{
			name: "scoped receipt is not a full receipt",
			in: ViewInput{
				HasReceipt: true, TreeHash: current, Target: "scoped:docs-only",
				VerifiedAt:  "2026-12-24T00:00:00+00:00",
				CurrentTree: current, CurrentTreeKnown: true,
				Worktree: "repo", ConfigCommand: []string{"go", "test", "./..."},
			},
			wantScope: ScopeScoped, wantStatus: StatusCurrent, wantSource: SourceUnknown,
			contains: []string{"scope=scoped:docs-only", "partial, not the full suite"},
		},
		{
			name: "acceptance receipt verified by key",
			in: ViewInput{
				HasReceipt: true, TreeHash: current, Target: "acceptance",
				VerifiedAt: "2026-12-24T00:00:00+00:00", AcceptanceKey: "k",
				CurrentTree: current, CurrentTreeKnown: true,
				Worktree:             "repo",
				AcceptanceCommand:    []string{"python", "scripts/run_acceptance.py"},
				AcceptanceKeyMatches: true,
			},
			wantScope: ScopeAcceptance, wantStatus: StatusCurrent, wantSource: SourceUnknown,
			contains: []string{"scope=acceptance", "python scripts/run_acceptance.py (verified by acceptance key)", "acceptance: verified (recorded tree)"},
		},
		{
			name: "historical receipt with missing fields shows unknown",
			in: ViewInput{
				HasReceipt: true, TreeHash: current, Target: "",
				CurrentTree: current, CurrentTreeKnown: true,
				Worktree: "repo",
			},
			wantScope: ScopeUnknown, wantStatus: StatusCurrent, wantSource: SourceUnknown,
			contains: []string{"scope=unknown", "verified_at: unknown", "command: unknown (legacy receipt)"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := Describe(tc.in)
			if view.Scope != tc.wantScope {
				t.Errorf("scope = %v, want %v", view.Scope, tc.wantScope)
			}
			if view.Status != tc.wantStatus {
				t.Errorf("status = %v, want %v", view.Status, tc.wantStatus)
			}
			if view.Source != tc.wantSource {
				t.Errorf("source = %v, want %v", view.Source, tc.wantSource)
			}
			text := view.RenderText()
			markdown := view.RenderMarkdown()
			for _, want := range tc.contains {
				if !strings.Contains(text, want) && !strings.Contains(markdown, want) {
					t.Errorf("output missing %q:\n%s", want, text)
				}
			}
			for _, unwanted := range tc.notContain {
				if strings.Contains(text, unwanted) || strings.Contains(markdown, unwanted) {
					t.Errorf("output must not contain %q:\n%s", unwanted, text)
				}
			}
			if strings.Contains(text, "Flow") || strings.Contains(markdown, "Flow") {
				t.Errorf("output must not hardcode external product name 'Flow':\n%s\n---\n%s", text, markdown)
			}
			if !strings.Contains(markdown, "does not replace CI or independent verification") {
				t.Errorf("markdown output must carry the read-only disclaimer:\n%s", markdown)
			}
			nonEmpty := 0
			for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
				if strings.TrimSpace(line) != "" {
					nonEmpty++
				}
			}
			if nonEmpty > 8 {
				t.Errorf("compact receipt text exceeded 8 lines (%d):\n%s", nonEmpty, text)
			}
		})
	}
}

func TestViewSanitizesAbsolutePaths(t *testing.T) {
	for _, root := range []string{
		strings.Join([]string{"", "home", "someone", "secret-repo"}, "/"),
		strings.Join([]string{"C:", "Users", "someone", "secret-repo"}, "\\"),
		strings.Join([]string{"", "", "server", "share", "secret-repo"}, "\\"),
	} {
		view := Describe(ViewInput{Worktree: root, ConfigCommand: []string{"go", "test", root, "--dir=" + root}})
		text := view.RenderText()
		if strings.Contains(text, root) || !strings.Contains(text, "<absolute-path>") {
			t.Errorf("absolute path not replaced: %q", text)
		}
	}
}

func TestMarkdownOmitsArgumentsAndInvalidMetadata(t *testing.T) {
	secret := "synthetic-private-argument"
	tree := strings.Repeat("a", 40)
	view := Describe(ViewInput{HasReceipt: true, TreeHash: tree, CurrentTree: tree, CurrentTreeKnown: true,
		Target: "scoped:bad/label/" + secret, VerifiedAt: "invalid " + secret,
		ConfigCommand: []string{"go", "test", "--token=" + secret}, Head: "bad" + secret,
	})
	markdown := view.RenderMarkdown()
	if strings.Contains(markdown, secret) || strings.Contains(markdown, "bad/label") {
		t.Fatalf("unsafe export: %s", markdown)
	}
	if !strings.Contains(markdown, "arguments omitted") || !strings.Contains(markdown, "unknown") {
		t.Fatalf("missing conservative disclosure: %s", markdown)
	}
}

func TestAcceptanceMarkdownOmitsVerifiedArguments(t *testing.T) {
	tree := strings.Repeat("b", 40)
	private := "synthetic-private-argument"
	view := Describe(ViewInput{HasReceipt: true, TreeHash: tree, CurrentTree: tree, CurrentTreeKnown: true,
		Target: "acceptance", AcceptanceKeyMatches: true,
		AcceptanceCommand: []string{"python", "verify.py", "--credential=" + private},
	})
	markdown := view.RenderMarkdown()
	if strings.Contains(markdown, private) || !strings.Contains(markdown, "verified by acceptance key") {
		t.Fatalf("invalid acceptance export: %s", markdown)
	}
}

func TestScopedCacheMetadataDoesNotEstablishReuse(t *testing.T) {
	tree := strings.Repeat("c", 40)
	timestamp := "2026-12-23T00:00:00+00:00"
	view := Describe(ViewInput{HasReceipt: true, TreeHash: tree, CurrentTree: tree, CurrentTreeKnown: true,
		Target: "scoped:frontend,docs", VerifiedAt: timestamp, HasLastPass: true,
		LastPassTree: tree, LastPassVerifiedAt: timestamp,
	})
	if view.CacheRecordMatches || view.Scope != ScopeScoped || view.Source != SourceUnknown {
		t.Fatalf("scoped receipt cannot be full-suite reuse: %+v", view)
	}
}

func TestExpiredAcceptanceIsNotCurrent(t *testing.T) {
	view := Describe(ViewInput{HasReceipt: true, TreeHash: strings.Repeat("a", 40), CurrentTree: strings.Repeat("b", 40),
		CurrentTreeKnown: true, Target: "acceptance", AcceptanceKeyMatches: true, AcceptanceCommand: []string{"verify"},
	})
	if view.Status != StatusExpired || !strings.Contains(view.AcceptanceNote, "recorded tree") || !strings.Contains(view.StopEvidence, "expired") {
		t.Fatalf("expired acceptance conflated with current Stop: %+v", view)
	}
}

func TestNewPassWithProvenanceClonesSummary(t *testing.T) {
	orig := &ImpactSummary{Ran: 2, Reused: 1, Total: 3, Units: []string{"pkg/a"}, Triggers: []string{"e2e"}}
	proof := NewPassWithProvenance("tree1", "impact:2/3", "2026-12-24T00:00:00Z", "", "prev", ProvenanceMixed, "base1", orig)
	orig.Units[0] = "mutated"
	orig.Triggers[0] = "mutated"
	if proof.Source != ProvenanceMixed || proof.BaselineTree != "base1" || proof.AcceptanceKey != "prev" || proof.FailCount != 0 {
		t.Fatalf("unexpected proof: %+v", proof)
	}
	if proof.ImpactSummary == nil || proof.ImpactSummary.Units[0] != "pkg/a" || proof.ImpactSummary.Triggers[0] != "e2e" {
		t.Fatalf("summary was not cloned: %+v", proof.ImpactSummary)
	}
}

func TestViewImpactAndProvenanceDisclosure(t *testing.T) {
	tree := strings.Repeat("a", 40)
	base := strings.Repeat("b", 40)
	privatePath := strings.Join([]string{"", "home", "alice", "secret-unit"}, "/")

	cases := []struct {
		name       string
		source     string
		wantSource ViewSource
		wantText   string
	}{
		{"executed", "executed", SourceExecuted, "source=executed"},
		{"reused", "reused", SourceReused, "source=reused"},
		{"mixed", "mixed", SourceMixed, "source=mixed"},
		{"empty-legacy", "", SourceUnknown, "source=unknown"},
		{"unknown-string", "magic", SourceUnknown, "source=unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := Describe(ViewInput{
				HasReceipt:       true,
				TreeHash:         tree,
				Target:           "impact:3/21",
				VerifiedAt:       "2026-12-24T00:00:00+00:00",
				CurrentTree:      tree,
				CurrentTreeKnown: true,
				Worktree:         "repo",
				Source:           tc.source,
				BaselineTree:     base,
				ImpactSummary: &ImpactSummary{
					Ran:      3,
					Reused:   18,
					Total:    21,
					Units:    []string{"internal/config", privatePath},
					Triggers: []string{"e2e-cli"},
				},
			})
			if view.Scope != ScopeImpact || view.ScopeLabel != "impact:3/21" {
				t.Fatalf("scope = %v label = %q", view.Scope, view.ScopeLabel)
			}
			if view.Source != tc.wantSource {
				t.Fatalf("source = %v, want %v", view.Source, tc.wantSource)
			}
			if view.BaselineTree != base[:10] {
				t.Fatalf("baseline = %q, want %q", view.BaselineTree, base[:10])
			}
			text := view.RenderText()
			for _, want := range []string{"scope=impact:3/21", "baseline: " + base[:10], tc.wantText, "impact: ran=3 reused=18 total=21", "impact_units: internal/config, <absolute-path>", "impact_triggers: e2e-cli"} {
				if !strings.Contains(text, want) {
					t.Errorf("text missing %q:\n%s", want, text)
				}
			}
			if strings.Contains(text, privatePath) {
				t.Errorf("text leaked raw absolute path:\n%s", text)
			}
			md := view.RenderMarkdown()
			for _, want := range []string{"impact (impact:3/21)", base[:10], "ran=3 reused=18 total=21", "names omitted"} {
				if !strings.Contains(md, want) {
					t.Errorf("markdown missing %q:\n%s", want, md)
				}
			}
			for _, forbidden := range []string{"internal/config", "e2e-cli", privatePath} {
				if strings.Contains(md, forbidden) {
					t.Errorf("markdown must omit raw unit/trigger %q:\n%s", forbidden, md)
				}
			}
		})
	}

	for _, bad := range []string{"impact:22/21", "impact:bad", "impact:1/-2", "impact:"} {
		view := Describe(ViewInput{HasReceipt: true, TreeHash: tree, Target: bad, CurrentTree: tree, CurrentTreeKnown: true})
		if view.Scope != ScopeImpact || view.ScopeLabel != "impact:unknown" {
			t.Errorf("%q -> scope=%v label=%q, want ScopeImpact/impact:unknown", bad, view.Scope, view.ScopeLabel)
		}
	}
}
