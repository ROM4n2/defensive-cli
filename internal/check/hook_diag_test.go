package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func initHookDiagRepo(t *testing.T) (string, string) {
	t.Helper()
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("config", "user.name", "Hook Diag")
	runGit("config", "user.email", "diag@example.invalid")
	runGit("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-qm", "seed")
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("cannot resolve git dir")
	}
	hooksDir := filepath.Join(gitDir, "dfs-hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit("config", "core.hooksPath", ".git/dfs-hooks")
	return repo, gitDir
}

func TestDiagnoseOverlayHook(t *testing.T) {
	t.Run("legacy v3 cross-worktree hook emits warning without blocking", func(t *testing.T) {
		repo, gitDir := initHookDiagRepo(t)
		other := filepath.Join(t.TempDir(), "other-wt", ".githooks", "pre-commit.adopted")
		if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(other, []byte("#!/usr/bin/env sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		body := "#!/usr/bin/env sh\n# dfs-overlay-hook-version: 3\nUPSTREAM_HOOK=\"" + filepath.ToSlash(other) + "\"\n"
		if err := os.WriteFile(filepath.Join(gitDir, "dfs-hooks", "pre-commit"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		eventsPath := storage.CLIEventsPath(gitDir)
		res := PreCommit(Options{ExplicitCwd: repo, Version: "5.2.1-dev"})
		if res.ExitCode != 0 {
			t.Fatalf("PreCommit should not block on hook anomaly, got exit=%d events=%+v", res.ExitCode, res.Events)
		}
		events := storage.LoadCLIEvents(eventsPath)
		nonSlow := nonSlowCheckEvents(events)
		if len(nonSlow) != 1 || nonSlow[0].Kind != storage.CLIEventHookUpstreamAnomaly || nonSlow[0].Severity != storage.CLIEventSeverityWarn {
			t.Fatalf("unexpected events: nonSlow=%+v raw=%+v", nonSlow, events)
		}
		if !strings.Contains(nonSlow[0].Detail, "another worktree") {
			t.Fatalf("unexpected detail: %q", nonSlow[0].Detail)
		}

		// Simulate high-load slow_check co-emission deterministically.
		if err := os.Remove(eventsPath); err != nil {
			t.Fatal(err)
		}
		prev := slowCheckThreshold
		slowCheckThreshold = -1
		defer func() { slowCheckThreshold = prev }()

		res = PreCommit(Options{ExplicitCwd: repo, Version: "5.2.1-dev"})
		if res.ExitCode != 0 {
			t.Fatalf("PreCommit should not block on hook anomaly with slow_check, got exit=%d events=%+v", res.ExitCode, res.Events)
		}
		events = storage.LoadCLIEvents(eventsPath)
		seenSlow := false
		for _, ev := range events {
			if ev.Kind == storage.CLIEventSlowCheck {
				seenSlow = true
				break
			}
		}
		if !seenSlow {
			t.Fatalf("expected co-emitted slow_check event, got %+v", events)
		}
		nonSlow = nonSlowCheckEvents(events)
		if len(nonSlow) != 1 || nonSlow[0].Kind != storage.CLIEventHookUpstreamAnomaly || nonSlow[0].Severity != storage.CLIEventSeverityWarn {
			t.Fatalf("unexpected events alongside slow_check: nonSlow=%+v raw=%+v", nonSlow, events)
		}
		if !strings.Contains(nonSlow[0].Detail, "another worktree") {
			t.Fatalf("unexpected detail alongside slow_check: %q", nonSlow[0].Detail)
		}
	})

	t.Run("missing repo-relative upstream hook emits warning", func(t *testing.T) {
		repo, gitDir := initHookDiagRepo(t)
		body := "#!/usr/bin/env sh\n# dfs-overlay-hook-version: 4\nUPSTREAM_HOOK_REL=\".githooks/pre-commit.adopted\"\nUPSTREAM_HOOK=\"\"\n"
		if err := os.WriteFile(filepath.Join(gitDir, "dfs-hooks", "pre-commit"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		diagnoseOverlayHook(repo, "5.2.1-dev")
		events := storage.LoadCLIEvents(storage.CLIEventsPath(gitDir))
		if len(events) != 1 || events[0].Kind != storage.CLIEventHookUpstreamAnomaly {
			t.Fatalf("unexpected events: %+v", events)
		}
		if !strings.Contains(events[0].Detail, ".githooks/pre-commit.adopted") {
			t.Fatalf("unexpected detail: %q", events[0].Detail)
		}
	})

	t.Run("valid v4 hook emits no event", func(t *testing.T) {
		repo, gitDir := initHookDiagRepo(t)
		target := filepath.Join(repo, ".githooks", "pre-commit.adopted")
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("#!/usr/bin/env sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		body := "#!/usr/bin/env sh\n# dfs-overlay-hook-version: 4\nUPSTREAM_HOOK_REL=\".githooks/pre-commit.adopted\"\nUPSTREAM_HOOK=\"\"\n"
		if err := os.WriteFile(filepath.Join(gitDir, "dfs-hooks", "pre-commit"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		diagnoseOverlayHook(repo, "5.2.1-dev")
		if events := storage.LoadCLIEvents(storage.CLIEventsPath(gitDir)); len(events) != 0 {
			t.Fatalf("expected zero events, got %+v", events)
		}
	})
}

func TestReadAttributeLinesFindsCommonGitDirInLinkedWorktree(t *testing.T) {
	repo, gitDir := initHookDiagRepo(t)
	attrPath := filepath.Join(gitDir, "info", "attributes")
	if err := os.MkdirAll(filepath.Dir(attrPath), 0o755); err != nil {
		t.Fatal(err)
	}
	const pin = ".githooks/** text eol=lf"
	if err := os.WriteFile(attrPath, []byte(pin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(t.TempDir(), "wt-attrs")
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-b", "feat/wt-attrs", linked)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	lines := readAttributeLines(linked)
	found := false
	for _, line := range lines {
		if strings.TrimSpace(line) == pin {
			found = true
		}
	}
	if !found {
		t.Fatalf("readAttributeLines(linked) missed %q: %+v", pin, lines)
	}
}
