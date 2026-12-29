package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallLinkedWorktreeResolvesActiveWorktreeHooksAndExternalHook(t *testing.T) {
	repo := initRepo(t)
	hooks := filepath.Join(repo, ".githooks")
	marker := filepath.Join(t.TempDir(), "hook-marker.txt")
	markerPosix := resolvedPosixPath(marker)
	writeFile(t, filepath.Join(hooks, "pre-commit.adopted"), "#!/usr/bin/env sh\nprintf 'primary-pre-commit\\n' >> \""+markerPosix+"\"\nexit 0\n")
	writeFile(t, filepath.Join(hooks, "pre-push"), "#!/usr/bin/env sh\nprintf 'primary-pre-push\\n' >> \""+markerPosix+"\"\nexit 0\n")
	runGit(t, repo, "add", ".githooks")
	runGit(t, repo, "commit", "-m", "chore: primary hooks")

	result := Install(repo, Options{Agent: "none"})
	if result.ExitCode != 0 {
		t.Fatalf("install failed: %+v", result)
	}

	secondary := filepath.Join(t.TempDir(), "wt-secondary")
	runGit(t, repo, "worktree", "add", "-b", "feat/wt-hook", secondary)
	writeFile(t, filepath.Join(secondary, ".githooks", "pre-commit.adopted"), "#!/usr/bin/env sh\nprintf 'secondary-pre-commit\\n' >> \""+markerPosix+"\"\nexit 0\n")
	if err := os.Chmod(filepath.Join(secondary, ".githooks", "pre-commit.adopted"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(secondary, ".githooks", "pre-push"), "#!/usr/bin/env sh\nprintf 'secondary-pre-push\\n' >> \""+markerPosix+"\"\nexit 0\n")
	// Keep pre-push non-executable (0o644) to prove forwarders fall back to sh on Unix.
	if err := os.Chmod(filepath.Join(secondary, ".githooks", "pre-push"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Locate a POSIX shell derived dynamically from git on PATH.
	shPath := findPOSIXShell(t)
	fakeBinDir := t.TempDir()
	fakeCLI := filepath.Join(fakeBinDir, "dfs-cli")
	writeFile(t, fakeCLI, "#!/usr/bin/env sh\nexit 0\n")
	_ = os.Chmod(fakeCLI, 0o755)

	// Re-render shared pre-commit hook using fakeCLI so we test hook resolution without building the binary.
	overlayPath := filepath.Join(repo, ".git", "dfs-hooks", "pre-commit")
	upstream := detectUpstream(repo, filepath.Join(repo, ".git"))
	rel, abs := classifyHookTarget(repo, upstream)
	if rel != ".githooks/pre-commit.adopted" || abs != "" {
		t.Fatalf("classifyHookTarget = (%q, %q), want (.githooks/pre-commit.adopted, \"\")", rel, abs)
	}
	if err := os.WriteFile(overlayPath, renderHook(hookTemplate, rel, abs, resolvedPosixPath(fakeCLI)), 0o755); err != nil {
		t.Fatal(err)
	}

	// Execute shared pre-commit and pre-push forwarder from secondary worktree.
	for _, hookName := range []string{"pre-commit", "pre-push"} {
		cmd := exec.Command(shPath, filepath.Join(repo, ".git", "dfs-hooks", hookName))
		cmd.Dir = secondary
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s in secondary worktree failed: %v\n%s", hookName, err, out)
		}
	}
	gotBytes, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(strings.ReplaceAll(string(gotBytes), "\r\n", "\n"))
	if got != "secondary-pre-commit\nsecondary-pre-push" {
		t.Fatalf("hook marker = %q, want secondary hooks to execute", got)
	}

	// External upstream hook outside repoRoot stays absolute.
	extDir := t.TempDir()
	extHook := filepath.Join(extDir, "pre-commit")
	writeFile(t, extHook, "#!/usr/bin/env sh\nexit 0\n")
	extRel, extAbs := classifyHookTarget(repo, extHook)
	if extRel != "" || extAbs != resolvedPosixPath(extHook) {
		t.Fatalf("external classifyHookTarget = (%q, %q), want (\"\", %q)", extRel, extAbs, resolvedPosixPath(extHook))
	}
}

func findPOSIXShell(t *testing.T) string {
	t.Helper()
	if gitPath, err := exec.LookPath("git"); err == nil {
		gitDir := filepath.Dir(gitPath)
		for _, rel := range []string{
			filepath.Join("..", "bin", "sh.exe"),
			filepath.Join("..", "usr", "bin", "sh.exe"),
		} {
			candidate := filepath.Join(gitDir, rel)
			if isRegularFile(candidate) {
				return candidate
			}
		}
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		return sh
	}
	t.Skip("no POSIX shell available")
	return ""
}
