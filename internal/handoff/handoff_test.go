package handoff

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func initRepo(t *testing.T) string {
	t.Helper()
	gitConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", gitConfig)
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.name", "Test User")
	runGit(t, repo, "config", "user.email", "test@example.invalid")
	writeFile(t, filepath.Join(repo, "README.md"), "# Sample Repo\n")
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "chore: initial commit")
	return repo
}

func runGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", repo}, args...)...)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func ignoreDFS(t *testing.T, repo string) {
	t.Helper()
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	existing, err := os.ReadFile(exclude)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	body := string(existing)
	if !strings.Contains(body, ".dfs/") {
		body += ".dfs/\n"
	}
	if err := os.WriteFile(exclude, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRotateScaffoldsHeaderAndSecondRotatePreservesPrevious(t *testing.T) {
	repo := initRepo(t)
	ignoreDFS(t, repo)
	sha := runGit(t, repo, "rev-parse", "HEAD")

	fixedTime := time.Date(2026, 12, 29, 21, 45, 0, 0, time.FixedZone("CST", 8*3600))
	prevNow := nowTime
	nowTime = func() time.Time { return fixedTime }
	t.Cleanup(func() { nowTime = prevNow })

	first := Rotate(Options{ExplicitCwd: repo, Target: "."})
	if first.ExitCode != 0 {
		t.Fatalf("first rotate = %+v", first)
	}
	wantUpdatedAt := fixedTime.Format(time.RFC3339)
	if first.HeadSHA != sha || first.Branch != "main" || first.UpdatedAt != wantUpdatedAt || first.Rotated || first.PrevPath != nil {
		t.Fatalf("first rotate fields = %+v", first)
	}
	handoffPath := filepath.Join(repo, filepath.FromSlash(HandoffRel))
	header, err := os.ReadFile(handoffPath)
	if err != nil {
		t.Fatal(err)
	}
	wantHeader := "---\nhead_sha: " + sha + "\nbranch: main\nupdated_at: " + wantUpdatedAt + "\n---\n"
	if string(header) != wantHeader {
		t.Fatalf("header = %q", header)
	}
	verify := Verify(Options{ExplicitCwd: repo, Target: "."})
	if verify.ExitCode != 0 || !strings.Contains(verify.Pass, "head_sha="+sha[:10]) {
		t.Fatalf("verify = %+v", verify)
	}

	writeFile(t, handoffPath, string(header)+"# Handoff body\n")
	second := Rotate(Options{ExplicitCwd: repo, Target: "."})
	if second.ExitCode != 0 || !second.Rotated || second.PrevPath == nil || *second.PrevPath != HandoffPrevRel {
		t.Fatalf("second rotate = %+v", second)
	}
	prev, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(HandoffPrevRel)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(prev), "# Handoff body") {
		t.Fatalf("prev body = %q", prev)
	}
	reset, err := os.ReadFile(handoffPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(reset) != wantHeader {
		t.Fatalf("reset header = %q", reset)
	}
}

func TestVerifyRequiresIgnoredUntrackedFile(t *testing.T) {
	repo := initRepo(t)
	if result := Rotate(Options{ExplicitCwd: repo, Target: "."}); result.ExitCode != 0 {
		t.Fatalf("rotate = %+v", result)
	}
	notIgnored := Verify(Options{ExplicitCwd: repo, Target: "."})
	if notIgnored.ExitCode != 1 || len(notIgnored.Issues) != 1 ||
		!strings.Contains(notIgnored.Issues[0], "not ignored by git") {
		t.Fatalf("not ignored verify = %+v", notIgnored)
	}
	ignoreDFS(t, repo)
	if passed := Verify(Options{ExplicitCwd: repo, Target: "."}); passed.ExitCode != 0 {
		t.Fatalf("ignored verify = %+v", passed)
	}
	runGit(t, repo, "add", "-f", HandoffRel)
	tracked := Verify(Options{ExplicitCwd: repo, Target: "."})
	if tracked.ExitCode != 1 || !strings.Contains(strings.Join(tracked.Issues, "\n"), "is tracked by git") {
		t.Fatalf("tracked verify = %+v", tracked)
	}
}

func TestVerifyDetectsSHAAndBranchDrift(t *testing.T) {
	repo := initRepo(t)
	ignoreDFS(t, repo)
	handoffPath := filepath.Join(repo, filepath.FromSlash(HandoffRel))
	writeFile(t, handoffPath, "---\nhead_sha: deadbee\nbranch: main\n---\n")
	shaDrift := Verify(Options{ExplicitCwd: repo, Target: "."})
	if shaDrift.ExitCode != 1 || !strings.Contains(strings.Join(shaDrift.Issues, "\n"), "head_sha mismatch") {
		t.Fatalf("sha drift = %+v", shaDrift)
	}

	sha := runGit(t, repo, "rev-parse", "HEAD")
	runGit(t, repo, "checkout", "-b", "feat/other")
	writeFile(t, handoffPath, "---\nhead_sha: "+sha+"\nbranch: main\n---\n")
	branchDrift := Verify(Options{ExplicitCwd: repo, Target: "."})
	if branchDrift.ExitCode != 1 || !strings.Contains(strings.Join(branchDrift.Issues, "\n"), "branch mismatch") {
		t.Fatalf("branch drift = %+v", branchDrift)
	}

	writeFile(t, handoffPath, "---\nhead_sha: "+sha[:7]+"\nbranch: feat/other\n---\n")
	pass := Verify(Options{ExplicitCwd: repo, Target: "."})
	if pass.ExitCode != 0 || !strings.Contains(pass.Pass, "branch=feat/other") {
		t.Fatalf("short sha prefix = %+v", pass)
	}
}

func TestVerifyMissingAndOutsideRepository(t *testing.T) {
	repo := initRepo(t)
	ignoreDFS(t, repo)
	missing := Verify(Options{ExplicitCwd: repo, Target: "."})
	if missing.ExitCode != 1 || missing.Reason != "handoff verify: missing .dfs/handoff.md." {
		t.Fatalf("missing = %+v", missing)
	}
	plain := t.TempDir()
	outside := Verify(Options{ExplicitCwd: plain, Target: "."})
	if outside.ExitCode != 1 || !strings.Contains(outside.Reason, "requires a valid git repository") {
		t.Fatalf("outside = %+v", outside)
	}
	outsideRotate := Rotate(Options{ExplicitCwd: plain, Target: "."})
	if outsideRotate.ExitCode != 1 || !strings.Contains(outsideRotate.Reason, "requires a valid git repository") {
		t.Fatalf("outside rotate = %+v", outsideRotate)
	}
}

func TestRotateAndVerifyDetachedBranchAliases(t *testing.T) {
	repo := initRepo(t)
	ignoreDFS(t, repo)
	sha := runGit(t, repo, "rev-parse", "HEAD")
	runGit(t, repo, "checkout", "--detach", sha)
	rotated := Rotate(Options{ExplicitCwd: repo, Target: "."})
	if rotated.ExitCode != 0 || rotated.Branch != "detached" {
		t.Fatalf("detached rotate = %+v", rotated)
	}
	if pass := Verify(Options{ExplicitCwd: repo, Target: "."}); pass.ExitCode != 0 {
		t.Fatalf("detached verify = %+v", pass)
	}
	handoffPath := filepath.Join(repo, filepath.FromSlash(HandoffRel))
	for _, label := range []string{"DETACHED", "HEAD", "(DETACHED)"} {
		writeFile(t, handoffPath, "---\nhead_sha: "+sha+"\nbranch: "+label+"\n---\n")
		if pass := Verify(Options{ExplicitCwd: repo, Target: "."}); pass.ExitCode != 0 {
			t.Fatalf("label %s verify = %+v", label, pass)
		}
	}
	writeFile(t, handoffPath, "---\nhead_sha: "+sha+"\nbranch: main\n---\n")
	drift := Verify(Options{ExplicitCwd: repo, Target: "."})
	if drift.ExitCode != 1 || !strings.Contains(strings.Join(drift.Issues, "\n"), "branch mismatch: handoff=main live=DETACHED") {
		t.Fatalf("detached branch drift = %+v", drift)
	}
}

func TestVerifyReportsMissingFields(t *testing.T) {
	repo := initRepo(t)
	ignoreDFS(t, repo)
	handoffPath := filepath.Join(repo, filepath.FromSlash(HandoffRel))
	writeFile(t, handoffPath, "not frontmatter\n")
	result := Verify(Options{ExplicitCwd: repo, Target: "."})
	if result.ExitCode != 1 || len(result.Issues) != 2 {
		t.Fatalf("missing fields = %+v", result)
	}
	joined := strings.Join(result.Issues, "\n")
	if !strings.Contains(joined, "missing 'head_sha' in frontmatter") ||
		!strings.Contains(joined, "missing 'branch' in frontmatter") {
		t.Fatalf("issues = %q", joined)
	}
}

func TestParseFrontmatter(t *testing.T) {
	fields := parseFrontmatter("---\r\nhead_sha: \"abc123\"\r\nbranch: 'main'\r\nno colon\r\nempty:\r\n---\r\nbody: ignored\r\n")
	if fields["head_sha"] != "abc123" || fields["branch"] != "main" || fields["empty"] != "" {
		t.Fatalf("fields = %#v", fields)
	}
	if _, found := fields["body"]; found {
		t.Fatalf("body parsed as frontmatter: %#v", fields)
	}
	if got := parseFrontmatter("no header\n"); len(got) != 0 {
		t.Fatalf("missing header fields = %#v", got)
	}
	if got := parseFrontmatter("---\nhead_sha: x\n---"); got["head_sha"] != "x" {
		t.Fatalf("header at EOF fields = %#v", got)
	}
}
