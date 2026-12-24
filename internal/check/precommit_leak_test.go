package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreCommitStagedBlocksSecretNameMagicEOLPrivatePKMAndHostPath(t *testing.T) {
	repo := initCheckRepo(t, "")
	secret := "sk-" + strings.Repeat("A", 28)

	// 1. Secret token -> [LINE]
	writeRepoFile(t, repo, "app.py", "TOKEN = '"+secret+"'\n")
	pushTestGit(t, repo, "add", "app.py")
	res := PreCommit(Options{ExplicitCwd: repo})
	if res.ExitCode != 1 || !strings.Contains(checkEventText(res.Events), "[LINE]") {
		t.Fatalf("secret exit=%d events=%q", res.ExitCode, checkEventText(res.Events))
	}
	pushTestGit(t, repo, "reset", "-q", "HEAD", "app.py")
	_ = os.Remove(filepath.Join(repo, "app.py"))

	// 2. Literal .env sensitive filename on disk -> [NAME]
	envPath := filepath.Join(repo, ".env")
	if err := os.WriteFile(envPath, []byte("FOO=bar\n"), 0o644); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	pushTestGit(t, repo, "add", "-f", ".env")
	res = PreCommit(Options{ExplicitCwd: repo})
	if res.ExitCode != 1 || !strings.Contains(checkEventText(res.Events), "[NAME]") {
		t.Fatalf(".env exit=%d events=%q", res.ExitCode, checkEventText(res.Events))
	}
	pushTestGit(t, repo, "reset", "-q", "HEAD", ".env")
	if err := os.Remove(envPath); err != nil {
		t.Fatalf("remove .env: %v", err)
	}

	// 3. Container magic in .dat -> [MAGIC]
	datPath := filepath.Join(repo, "cache.dat")
	if err := os.WriteFile(datPath, []byte("\xfe\xed\xfe\xed00000000"), 0o644); err != nil {
		t.Fatal(err)
	}
	pushTestGit(t, repo, "add", "cache.dat")
	res = PreCommit(Options{ExplicitCwd: repo})
	if res.ExitCode != 1 || !strings.Contains(checkEventText(res.Events), "[MAGIC]") {
		t.Fatalf("magic exit=%d events=%q", res.ExitCode, checkEventText(res.Events))
	}
	pushTestGit(t, repo, "reset", "-q", "HEAD", "cache.dat")
	_ = os.Remove(datPath)

	// 4. CRLF in executable hook -> [EOL]
	writeRepoFile(t, repo, ".githooks/sibling", "#!/usr/bin/env sh\r\nexit 0\r\n")
	pushTestGit(t, repo, "add", ".githooks/sibling")
	res = PreCommit(Options{ExplicitCwd: repo})
	if res.ExitCode != 1 || !strings.Contains(checkEventText(res.Events), "[EOL]") {
		t.Fatalf("eol exit=%d events=%q", res.ExitCode, checkEventText(res.Events))
	}
	pushTestGit(t, repo, "reset", "-q", "HEAD", ".githooks/sibling")
	_ = os.Remove(filepath.Join(repo, ".githooks", "sibling"))

	// 5. Private path .dfs/ -> [PRIVATE]
	writeRepoFile(t, repo, ".dfs/handoff.md", "x\n")
	pushTestGit(t, repo, "add", "-f", ".dfs/handoff.md")
	res = PreCommit(Options{ExplicitCwd: repo})
	if res.ExitCode != 1 || !strings.Contains(checkEventText(res.Events), "[PRIVATE]") {
		t.Fatalf("private exit=%d events=%q", res.ExitCode, checkEventText(res.Events))
	}
	pushTestGit(t, repo, "reset", "-q", "HEAD", ".dfs/handoff.md")

	// 6. PKM keyword & host path -> [PKM] + [ABS_PATH]
	pkm := "coding-" + "vault-search"
	hostPath := "C:/" + "Users/alice/notes.md"
	writeRepoFile(t, repo, "notes.md", "call "+pkm+"\npath="+hostPath+"\n")
	pushTestGit(t, repo, "add", "notes.md")
	res = PreCommit(Options{ExplicitCwd: repo})
	text := checkEventText(res.Events)
	if res.ExitCode != 1 || !strings.Contains(text, "[PKM]") || !strings.Contains(text, "[ABS_PATH]") {
		t.Fatalf("pkm/path exit=%d events=%q", res.ExitCode, text)
	}
}

func TestPreCommitLeakExemptionsFixturePragmaAndAllowlist(t *testing.T) {
	repo := initCheckRepo(t, "")
	secret := "sk-" + strings.Repeat("B", 28)
	writeRepoFile(t, repo, "tests/fixtures/sample.txt", "key = "+secret+"\n")
	writeRepoFile(t, repo, "doc.md", "example = "+secret+"  # dfs-leak-ignore\n")
	writeRepoFile(t, repo, ".dfs/leak-allowlist", "path:custom_allow/*\nALLOW_TOKEN_LINE\n")
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	existing, _ := os.ReadFile(exclude)
	if err := os.WriteFile(exclude, append(existing, []byte(".dfs/\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, repo, "custom_allow/data.txt", "k="+secret+"\n")
	writeRepoFile(t, repo, "extra.py", "x = '"+secret+"'  # ALLOW_TOKEN_LINE\n")

	pushTestGit(t, repo, "add", "tests/fixtures/sample.txt", "doc.md", "custom_allow/data.txt", "extra.py")
	res := PreCommit(Options{ExplicitCwd: repo})
	if res.ExitCode != 0 {
		t.Fatalf("exemptions exit=%d events=%q", res.ExitCode, checkEventText(res.Events))
	}
}
