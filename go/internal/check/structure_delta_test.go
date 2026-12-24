package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkEventText(events []Event) string {
	var b strings.Builder
	for _, ev := range events {
		b.WriteString(ev.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func commitDelta(t *testing.T, repo string) string {
	t.Helper()
	pushTestGit(t, repo, "add", "-A")
	pushTestGit(t, repo, "commit", "-m", "structure fixture")
	return strings.TrimSpace(pushTestGit(t, repo, "rev-parse", "HEAD"))
}

func runStructDelta(repo, base string) Result {
	b := base
	return CI(Options{ExplicitCwd: repo, Only: "structure", StructureBase: &b})
}

func initPythonDebtRepo(t *testing.T) (string, string) {
	t.Helper()
	repo := initCheckRepo(t, "")
	writeRepoFile(t, repo, "data/repo_structure.json", `{"max_function_lines": 2, "allowed_func_len": 1}`)
	writeRepoFile(t, repo, "模块 old.py", "def old():\n    value = 1\n    return value\n")
	return repo, commitDelta(t, repo)
}

func TestStructureDeltaLineShiftAndUncommittedIgnored(t *testing.T) {
	repo, base := initPythonDebtRepo(t)
	writeRepoFile(t, repo, "模块 old.py", "\n\n\ndef old():\n    value = 1\n    return value\n")
	commitDelta(t, repo)
	writeRepoFile(t, repo, "untracked.py", "def incomplete():\n    pass\n")
	writeRepoFile(t, repo, "模块 old.py", "def dirty():\n    pass\n")
	status := pushTestGit(t, repo, "status", "--porcelain")
	res := runStructDelta(repo, base)
	text := checkEventText(res.Events)
	if res.ExitCode != 0 || !strings.Contains(text, "no new findings") {
		t.Fatalf("delta exit=%d events=%q", res.ExitCode, text)
	}
	if got := pushTestGit(t, repo, "status", "--porcelain"); got != status {
		t.Fatalf("delta mutated worktree status: before=%q after=%q", status, got)
	}
}

func TestStructureDeltaCrossFileFixDoesNotOffsetRegression(t *testing.T) {
	repo, base := initPythonDebtRepo(t)
	writeRepoFile(t, repo, "模块 old.py", "def old():\n    return 1\n")
	writeRepoFile(t, repo, "new.py", "def new():\n    value = 1\n    return value\n")
	commitDelta(t, repo)
	if legacy := CI(Options{ExplicitCwd: repo, Only: "structure"}); legacy.ExitCode != 0 {
		t.Fatalf("legacy full count exit=%d events=%q", legacy.ExitCode, checkEventText(legacy.Events))
	}
	res := runStructDelta(repo, base)
	text := checkEventText(res.Events)
	if res.ExitCode != 1 || !strings.Contains(text, "[FUNC_LEN] new.py:1: new()") || strings.Contains(text, "old.py") {
		t.Fatalf("delta exit=%d events=%q", res.ExitCode, text)
	}
}

func TestStructureDeltaScopedMethodsAndCycles(t *testing.T) {
	t.Run("scoped methods", func(t *testing.T) {
		repo := initCheckRepo(t, "")
		writeRepoFile(t, repo, "views.py", "class A:\n    def show(self):\n        pass\n")
		base := commitDelta(t, repo)
		writeRepoFile(t, repo, "views.py", "class B:\n    def show(self):\n        pass\n")
		commitDelta(t, repo)
		res := runStructDelta(repo, base)
		if res.ExitCode != 1 || !strings.Contains(checkEventText(res.Events), "[STUB] views.py:2: B.show()") {
			t.Fatalf("scoped methods exit=%d events=%q", res.ExitCode, checkEventText(res.Events))
		}
	})
	t.Run("new edge in existing cycle", func(t *testing.T) {
		repo := initCheckRepo(t, "")
		writeRepoFile(t, repo, "a.py", "import b\n")
		writeRepoFile(t, repo, "b.py", "import c\n")
		writeRepoFile(t, repo, "c.py", "import a\n")
		base := commitDelta(t, repo)
		writeRepoFile(t, repo, "a.py", "import b\nimport c\n")
		commitDelta(t, repo)
		res := runStructDelta(repo, base)
		text := checkEventText(res.Events)
		if res.ExitCode != 1 || !strings.Contains(text, "[CYCLE] a.py -> c.py") || strings.Contains(text, "[CYCLE] a.py -> b.py") {
			t.Fatalf("existing cycle edge exit=%d events=%q", res.ExitCode, text)
		}
	})
	t.Run("new cycle includes unchanged file edge", func(t *testing.T) {
		repo := initCheckRepo(t, "")
		writeRepoFile(t, repo, "left.py", "import right\n")
		writeRepoFile(t, repo, "right.py", "value = 1\n")
		base := commitDelta(t, repo)
		writeRepoFile(t, repo, "right.py", "import left\n")
		commitDelta(t, repo)
		res := runStructDelta(repo, base)
		text := checkEventText(res.Events)
		if res.ExitCode != 1 || !strings.Contains(text, "[CYCLE] left.py -> right.py") || !strings.Contains(text, "[CYCLE] right.py -> left.py") {
			t.Fatalf("new cycle exit=%d events=%q", res.ExitCode, text)
		}
	})
}

func TestStructureDeltaPolicyAndInvalidBasesFailClosed(t *testing.T) {
	repo, base := initPythonDebtRepo(t)
	writeRepoFile(t, repo, "data/repo_structure.json", `{"max_function_lines": 1000, "allowed_func_len": 1000}`)
	writeRepoFile(t, repo, "new.py", "def new():\n    value = 1\n    return value\n")
	commitDelta(t, repo)
	res := runStructDelta(repo, base)
	text := checkEventText(res.Events)
	if res.ExitCode != 1 || !strings.Contains(text, "uses the base policy") || !strings.Contains(text, "[FUNC_LEN] new.py:1: new()") {
		t.Fatalf("wider policy exit=%d events=%q", res.ExitCode, text)
	}

	repo2 := initCheckRepo(t, "")
	base2 := strings.TrimSpace(pushTestGit(t, repo2, "rev-parse", "HEAD"))
	missing := runStructDelta(repo2, "history-not-fetched")
	if missing.ExitCode != 1 || !strings.Contains(checkEventText(missing.Events), "cannot resolve Git revision") {
		t.Fatalf("missing base exit=%d events=%q", missing.ExitCode, checkEventText(missing.Events))
	}
	writeRepoFile(t, repo2, "broken.py", "def (\n")
	commitDelta(t, repo2)
	invalid := runStructDelta(repo2, base2)
	invText := checkEventText(invalid.Events)
	if invalid.ExitCode != 1 || !strings.Contains(invText, "broken.py:1") || !strings.Contains(invText, "cannot compare unparsed Python") {
		t.Fatalf("unparseable exit=%d events=%q", invalid.ExitCode, invText)
	}

	repo3 := initCheckRepo(t, "")
	defaultBranch := strings.TrimSpace(pushTestGit(t, repo3, "rev-parse", "--abbrev-ref", "HEAD"))
	pushTestGit(t, repo3, "switch", "-c", "other")
	writeRepoFile(t, repo3, "base.txt", "other branch\n")
	unrelated := commitDelta(t, repo3)
	pushTestGit(t, repo3, "switch", defaultBranch)
	diverged := runStructDelta(repo3, unrelated)
	if diverged.ExitCode != 1 || !strings.Contains(checkEventText(diverged.Events), "ancestor of HEAD") {
		t.Fatalf("diverged exit=%d events=%q", diverged.ExitCode, checkEventText(diverged.Events))
	}
}

func TestStructureFullAuditRootDFSPruneSemantics(t *testing.T) {
	// Isolate from host global excludesfile (which may globally ignore .dfs/).
	emptyGitConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(emptyGitConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", emptyGitConfig)
	bad := "def too_long():\n" + strings.Repeat("    value = 1\n", 65) + "    return value\n"
	repo := initCheckRepo(t, "")
	base := strings.TrimSpace(pushTestGit(t, repo, "rev-parse", "HEAD"))
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.WriteFile(exclude, []byte("/.dfs/\n/ignored.py\n/nested/.dfs/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, repo, ".dfs/private.py", bad)
	if res := CI(Options{ExplicitCwd: repo, Only: "structure"}); res.ExitCode != 0 {
		t.Fatalf("ignored root .dfs exit=%d events=%q", res.ExitCode, checkEventText(res.Events))
	}
	writeRepoFile(t, repo, "ignored.py", bad)
	writeRepoFile(t, repo, "nested/.dfs/source.py", bad)
	res := CI(Options{ExplicitCwd: repo, Only: "structure"})
	text := checkEventText(res.Events)
	if res.ExitCode != 1 || !strings.Contains(text, "[FUNC_LEN] ignored.py:") || !strings.Contains(text, "[FUNC_LEN] nested/.dfs/source.py:") || strings.Contains(text, ".dfs/private.py") {
		t.Fatalf("selective prune exit=%d events=%q", res.ExitCode, text)
	}
	pushTestGit(t, repo, "add", "-f", "--", ".dfs/private.py")
	tracked := CI(Options{ExplicitCwd: repo, Only: "structure"})
	if tracked.ExitCode != 1 || !strings.Contains(checkEventText(tracked.Events), "[FUNC_LEN] .dfs/private.py:") {
		t.Fatalf("tracked .dfs exit=%d events=%q", tracked.ExitCode, checkEventText(tracked.Events))
	}
	if d := runStructDelta(repo, base); d.ExitCode != 0 {
		t.Fatalf("staged-only .dfs delta exit=%d events=%q", d.ExitCode, checkEventText(d.Events))
	}
	commitDelta(t, repo)
	committed := runStructDelta(repo, base)
	if committed.ExitCode != 1 || !strings.Contains(checkEventText(committed.Events), "[FUNC_LEN] .dfs/private.py:") {
		t.Fatalf("committed .dfs delta exit=%d events=%q", committed.ExitCode, checkEventText(committed.Events))
	}

	repo2 := initCheckRepo(t, "")
	if err := os.WriteFile(filepath.Join(repo2, ".git", "info", "exclude"), []byte("/.dfs/handoff.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, repo2, ".dfs/source.py", "def incomplete():\n    pass\n")
	fileOnly := CI(Options{ExplicitCwd: repo2, Only: "structure"})
	if fileOnly.ExitCode != 1 || !strings.Contains(checkEventText(fileOnly.Events), "[STUB] .dfs/source.py:") {
		t.Fatalf("file-only ignore exit=%d events=%q", fileOnly.ExitCode, checkEventText(fileOnly.Events))
	}
}
