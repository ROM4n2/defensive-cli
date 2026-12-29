package check

import (
	"strings"
	"testing"
)

func TestSourceLineWarningsAndLimits(t *testing.T) {
	repo := initCheckRepo(t, "")
	writeRepoFile(t, repo, "data/repo_hygiene.json", `{"max_source_lines_patterns":{"*.d.ts":2000,"web/strict.d.ts":700}}`)
	writeRepoFile(t, repo, "under.go", strings.Repeat("// line\n", 500))
	writeRepoFile(t, repo, "warning.go", strings.Repeat("// line\n", 501))
	writeRepoFile(t, repo, "limit.go", strings.Repeat("// line\n", 1000))
	writeRepoFile(t, repo, "types.d.ts", strings.Repeat("// line\n", 1001))
	writeRepoFile(t, repo, "not-source.md", strings.Repeat("line\n", 501))
	w1CheckGit(t, repo, "add", ".")
	for _, result := range []Result{PreCommit(Options{ExplicitCwd: repo, Only: "hygiene"}), CI(Options{ExplicitCwd: repo, Only: "hygiene"})} {
		if result.ExitCode != 0 {
			t.Fatalf("wanted nonblocking warnings: %+v", result)
		}
		var notes []string
		for _, e := range result.Events {
			if e.Kind == EventNotice {
				notes = append(notes, e.Text)
			}
		}
		joined := strings.Join(notes, "\n")
		for _, name := range []string{"warning.go", "limit.go", "types.d.ts"} {
			if !strings.Contains(joined, name) {
				t.Errorf("missing notice for %s: %v", name, notes)
			}
		}
		for _, name := range []string{"under.go", "not-source.md"} {
			if strings.Contains(joined, name) {
				t.Errorf("unexpected notice for %s: %v", name, notes)
			}
		}
	}
	writeRepoFile(t, repo, "web/strict.d.ts", strings.Repeat("// line\n", 701))
	writeRepoFile(t, repo, "over.go", strings.Repeat("// line\n", 1001))
	w1CheckGit(t, repo, "add", ".")
	for _, result := range []Result{PreCommit(Options{ExplicitCwd: repo, Only: "hygiene"}), CI(Options{ExplicitCwd: repo, Only: "hygiene"})} {
		if result.ExitCode != 1 {
			t.Fatalf("wanted hard blocks: %+v", result)
		}
		var findings, notices []string
		for _, e := range result.Events {
			if e.Kind == EventFinding {
				findings = append(findings, e.Text)
			}
			if e.Kind == EventNotice {
				notices = append(notices, e.Text)
			}
		}
		for _, name := range []string{"web/strict.d.ts", "over.go"} {
			if !strings.Contains(strings.Join(findings, "\n"), "[BLOAT] "+name) {
				t.Errorf("missing BLOAT: %v", findings)
			}
			if strings.Contains(strings.Join(notices, "\n"), name) {
				t.Errorf("duplicate warning for hard block: %v", notices)
			}
		}
	}
}

func TestHygieneWarningsBounded(t *testing.T) {
	var warnings sourceWarnings
	for i := 0; i < 20; i++ {
		warnings.add("path.go", "501 lines")
	}
	events := warnings.events()
	if len(events) != 11 || !strings.Contains(events[10].Text, "20 source files") {
		t.Fatalf("unbounded or missing summary: %v", events)
	}
}

func TestCICompressesUnchangedBloatWarnings(t *testing.T) {
	repo := initCheckRepo(t, "")
	writeRepoFile(t, repo, "legacy1.go", strings.Repeat("// line\n", 510))
	writeRepoFile(t, repo, "legacy2.go", strings.Repeat("// line\n", 510))
	w1CheckGit(t, repo, "add", ".")
	w1CheckGit(t, repo, "commit", "-qm", "seed legacy large files")

	// Clean tree: unchanged legacy files collapse into 1 summary line.
	cleanRes := CI(Options{ExplicitCwd: repo, Only: "hygiene"})
	if cleanRes.ExitCode != 0 {
		t.Fatalf("expected exit 0: %+v", cleanRes)
	}
	var cleanNotices []string
	for _, e := range cleanRes.Events {
		if e.Kind == EventNotice {
			cleanNotices = append(cleanNotices, e.Text)
		}
	}
	if len(cleanNotices) != 1 || !strings.Contains(cleanNotices[0], "2 unchanged tracked file(s)") {
		t.Fatalf("expected single unchanged summary notice, got %v", cleanNotices)
	}

	// Modified legacy1.go emits individual line + 1-line summary for legacy2.go.
	writeRepoFile(t, repo, "legacy1.go", strings.Repeat("// mod\n", 510))
	dirtyRes := CI(Options{ExplicitCwd: repo, Only: "hygiene"})
	if dirtyRes.ExitCode != 0 {
		t.Fatalf("expected exit 0: %+v", dirtyRes)
	}
	var dirtyNotices []string
	for _, e := range dirtyRes.Events {
		if e.Kind == EventNotice {
			dirtyNotices = append(dirtyNotices, e.Text)
		}
	}
	if len(dirtyNotices) != 2 || !strings.Contains(dirtyNotices[0], "legacy1.go") || !strings.Contains(dirtyNotices[1], "1 unchanged tracked file(s)") {
		t.Fatalf("expected changed item plus unchanged summary, got %v", dirtyNotices)
	}
}
