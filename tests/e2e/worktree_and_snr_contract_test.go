package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinkedWorktreeSharedHookAndCompactReceiptContract(t *testing.T) {
	primary := initRepo(t, t.TempDir())
	marker := filepath.Join(t.TempDir(), "hook-marker.txt")
	t.Setenv("DFS_WT_MARKER", filepath.ToSlash(marker))

	writeFile(t, filepath.Join(primary, "go.mod"), "module example.com/wtcontract\n\ngo 1.26\n")
	writeFile(t, filepath.Join(primary, "ok_test.go"), "package wtcontract\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n")
	writeFile(t, filepath.Join(primary, ".githooks", "pre-commit.adopted"),
		"#!/usr/bin/env sh\nprintf 'primary\\n' >> \"$DFS_WT_MARKER\"\nexit 0\n")
	runGit(t, primary, "add", "-A")
	runGit(t, primary, "commit", "-m", "feat: seed primary")

	// Put the candidate binary on PATH before install so the generated hook embeds candidatePath.
	origPath := os.Getenv("PATH")
	t.Setenv("PATH", filepath.Dir(candidatePath)+string(os.PathListSeparator)+origPath)

	installOut := runCLI(t, primary, 0, []string{"install"})
	requireContains(t, installOut.Stdout, "dfs-hooks", "install mounted overlay hook")

	// Simulate shared <common-git-dir>/dfs-hooks path used across linked worktrees.
	sharedHooksDir := filepath.Join(primary, ".git", "dfs-hooks")
	runGit(t, primary, "config", "--local", "core.hooksPath", filepath.ToSlash(sharedHooksDir))

	secondary := filepath.Join(t.TempDir(), "wt-feature")
	runGit(t, primary, "worktree", "add", "-b", "feat/wt-contract", secondary)
	writeFile(t, filepath.Join(secondary, ".githooks", "pre-commit.adopted"),
		"#!/usr/bin/env sh\nprintf 'secondary\\n' >> \"$DFS_WT_MARKER\"\nexit 0\n")
	writeFile(t, filepath.Join(secondary, "change.txt"), "hello\n")
	runGit(t, secondary, "add", "-A")
	runGit(t, secondary, "commit", "-m", "feat: secondary commit")

	markerBytes, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read hook marker: %v", err)
	}
	gotMarker := strings.TrimSpace(strings.ReplaceAll(string(markerBytes), "\r\n", "\n"))
	if gotMarker != "secondary" {
		t.Fatalf("shared overlay hook ran %q, want %q", gotMarker, "secondary")
	}

	// Bare run + compact receipt inside linked worktree.
	runOut := runCLI(t, secondary, 0, []string{"run"})
	requireContains(t, runOut.Stdout, "verified: all @ tree ", "run verified line")
	requireContains(t, runOut.Stdout, "runner=go", "run runner provenance")
	requireContains(t, runOut.Stdout, "source=executed", "run source provenance")

	receiptOut := runCLI(t, secondary, 0, []string{"receipt"})
	if strings.Contains(receiptOut.Stdout, "wt-feature/wt-feature") {
		t.Fatalf("receipt duplicated worktree segment:\n%s", receiptOut.Stdout)
	}
	requireContains(t, receiptOut.Stdout, "worktree: wt-feature @ HEAD ", "clean worktree id")
	for _, want := range []string{"receipt: current", "scope=all", "runner=go", "source=executed", "command: go test ./..."} {
		requireContains(t, receiptOut.Stdout, want, "compact receipt field")
	}
	for _, banned := range []string{"unknown", "Flow", "not independent acceptance"} {
		if strings.Contains(receiptOut.Stdout, banned) {
			t.Fatalf("fresh receipt must not contain %q:\n%s", banned, receiptOut.Stdout)
		}
	}
	if lines := nonEmptyLines(receiptOut.Stdout); len(lines) > 8 {
		t.Fatalf("fresh receipt exceeded 8 lines (%d):\n%s", len(lines), receiptOut.Stdout)
	}
}

func TestGoMultiPackageOutputSNRContract(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, t.TempDir())
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/snr12\n\ngo 1.26\n")
	for i := 0; i < 12; i++ {
		pkg := fmt.Sprintf("pkg%02d", i)
		writeFile(t, filepath.Join(repo, pkg, "ok_test.go"),
			fmt.Sprintf("package %s\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n", pkg))
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "feat: 12 packages")

	runOut := runCLI(t, repo, 0, []string{"run"})
	requireContains(t, runOut.Stdout, "go: 12/12 ok (", "single-line Go pass summary")
	if strings.Contains(runOut.Stdout, "ok  \texample.com/snr12/pkg") || strings.Contains(runOut.Stdout, "ok example.com/snr12/pkg") {
		t.Fatalf("must not emit per-package ok lines:\n%s", runOut.Stdout)
	}
	if lines := nonEmptyLines(runOut.Stdout); len(lines) > 4 {
		t.Fatalf("multi-package Go success output exceeded 4 lines (%d):\n%s", len(lines), runOut.Stdout)
	}
}

func TestPolyglotNoTomlUnmatchedDiffLogsEventAndStaysFailClosed(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, t.TempDir())
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/polyglot\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repo, "ok_test.go"), "package polyglot\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n")
	writeFile(t, filepath.Join(repo, "android", "App.kt"), "fun main() {}\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "feat: polyglot seed")

	// Modify only a Kotlin file in a repo without .dfs.toml.
	writeFile(t, filepath.Join(repo, "android", "App.kt"), "fun main() { println(1) }\n")

	runOut := runCLI(t, repo, 0, []string{"run"})
	requireContains(t, runOut.Stdout, "go: 1/1 ok (", "fail-closed Go run executed")
	requireContains(t, runOut.Stdout, "runner=go", "honest runner attribution")
	requireContains(t, runOut.Stdout, "[NOTE] no go files changed", "1-line configuration guidance")

	eventsOut := runCLI(t, repo, 0, []string{"inspect", "--events"})
	requireContains(t, eventsOut.Stdout, "[warn] unmatched_diff_runner", "unmatched diff event recorded")
	requireContains(t, eventsOut.Stdout, ".kt", "changed extension recorded")
}

func nonEmptyLines(text string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}
