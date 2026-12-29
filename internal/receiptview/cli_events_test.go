package receiptview

import (
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/storage"
)

func TestShowCLIEventsTerminalOnlyNotMarkdown(t *testing.T) {
	repo := receiptRepo(t)
	receiptSave(t, repo, storage.Record{
		TreeHash: receiptTree(t, repo), Target: "all",
		VerifiedAt: "2026-12-25T00:00:00+00:00",
	})
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("cannot resolve git dir")
	}

	// Before any events exist, capture baseline terminal output.
	baseline := Show(Options{ExplicitCwd: repo})
	if baseline.ExitCode != 0 {
		t.Fatalf("baseline failed: %+v", baseline)
	}
	if strings.Contains(baseline.Text, "CLI notices") {
		t.Fatalf("baseline unexpectedly had CLI notices:\n%s", baseline.Text)
	}

	// Append a CLI event.
	if err := storage.AppendCLIEvent(storage.CLIEventsPath(gitDir), storage.CLIEvent{
		Timestamp: "2026-12-25T00:01:00Z",
		Kind:      storage.CLIEventImpactFallback,
		Command:   "run",
		Version:   "5.0.1",
		Detail:    "missing baseline triggered full fallback",
	}); err != nil {
		t.Fatal(err)
	}

	term := Show(Options{ExplicitCwd: repo, Markdown: false})
	if term.ExitCode != 0 {
		t.Fatalf("terminal receipt failed: %+v", term)
	}
	wantNotice := "CLI notices: 1 event(s), latest=impact_fallback — run `dfs-cli inspect --events`"
	if !strings.Contains(term.Text, wantNotice) {
		t.Fatalf("terminal receipt missing compact CLI notices line %q:\n%s", wantNotice, term.Text)
	}
	if strings.Contains(term.Text, "missing baseline triggered full fallback") {
		t.Fatalf("terminal receipt should keep details in inspect --events:\n%s", term.Text)
	}

	md := Show(Options{ExplicitCwd: repo, Markdown: true})
	if md.ExitCode != 0 {
		t.Fatalf("markdown receipt failed: %+v", md)
	}
	if strings.Contains(md.Text, "CLI notices") || strings.Contains(md.Text, "missing baseline") || strings.Contains(md.Text, "impact_fallback") {
		t.Fatalf("markdown receipt leaked CLI events:\n%s", md.Text)
	}
}
