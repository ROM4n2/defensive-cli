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
				Worktree: "repo", ConfigCommand: []string{"go", "test", "./..."},
			},
			wantScope: ScopeFull, wantStatus: StatusCurrent, wantSource: SourceExecuted,
			contains: []string{"full (all)", "current", "executed"},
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
			contains: []string{"expired", "worktree changed after"},
		},
		{
			// Issue #45 case (d): reuse keeps the original timestamp.
			name: "reuse",
			in: ViewInput{
				HasReceipt: true, TreeHash: current, Target: "all",
				VerifiedAt:  "2026-12-23T00:00:00+00:00",
				CurrentTree: current, CurrentTreeKnown: true,
				Worktree: "repo", ConfigCommand: []string{"go", "test", "./..."},
				HasLastPass: true, LastPassTree: current, LastPassVerifiedAt: "2026-12-23T00:00:00+00:00",
			},
			wantScope: ScopeFull, wantStatus: StatusCurrent, wantSource: SourceReused,
			contains: []string{"reused", "not re-executed"},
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
			wantScope: ScopeScoped, wantStatus: StatusCurrent, wantSource: SourceExecuted,
			contains: []string{"scoped (scoped:docs-only)", "partial, not the full suite"},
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
			wantScope: ScopeAcceptance, wantStatus: StatusCurrent, wantSource: SourceExecuted,
			contains: []string{"independent acceptance (acceptance)", "python scripts/run_acceptance.py (verified by acceptance key)"},
		},
		{
			name: "historical receipt with missing fields shows unknown",
			in: ViewInput{
				HasReceipt: true, TreeHash: current, Target: "",
				CurrentTree: current, CurrentTreeKnown: true,
				Worktree: "repo",
			},
			wantScope: ScopeUnknown, wantStatus: StatusCurrent, wantSource: SourceUnknown,
			contains: []string{"scope: unknown", "verified at: unknown", "command: unknown"},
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
			if !strings.Contains(text, "does not replace CI or Flow independent verification") {
				t.Errorf("text output must carry the read-only disclaimer:\n%s", text)
			}
			if !strings.Contains(markdown, "does not replace CI or Flow independent verification") {
				t.Errorf("markdown output must carry the read-only disclaimer:\n%s", markdown)
			}
		})
	}
}

func TestViewSanitizesAbsolutePaths(t *testing.T) {
	view := Describe(ViewInput{
		HasReceipt: true, TreeHash: "0123456789abcdef0123456789abcdef01234567",
		Target: "all", VerifiedAt: "2026-12-24T00:00:00+00:00",
		CurrentTree: "0123456789abcdef0123456789abcdef01234567", CurrentTreeKnown: true,
		Worktree:      "/home/someone/secret-repo",
		ConfigCommand: []string{"go", "test", "/home/someone/secret-repo/..."},
	})
	text := view.RenderText() + view.RenderMarkdown()
	if strings.Contains(text, "/home/someone") {
		t.Errorf("output must not contain absolute paths:\n%s", text)
	}
	if !strings.Contains(text, "<absolute-path>") {
		t.Errorf("absolute paths must be replaced with a marker:\n%s", text)
	}
}
