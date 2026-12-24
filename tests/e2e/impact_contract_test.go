package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/internal/storage"
)

func TestImpactReportUsesVerifiedTreeAndNativeTestImports(t *testing.T) {
	repo := initRepo(t, t.TempDir())
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.org/impact\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repo, "leaf", "leaf.go"), "package leaf\nfunc Value() int {return 1}\n")
	writeFile(t, filepath.Join(repo, "consumer", "consumer.go"), "package consumer\n")
	writeFile(t, filepath.Join(repo, "consumer", "consumer_test.go"), "package consumer_test\nimport(\"testing\";\"example.org/impact/leaf\")\nfunc TestValue(t *testing.T){ t.Fatal(leaf.Value()) }\n")
	writeFile(t, filepath.Join(repo, "e2e", "e2e_test.go"), "package e2e\nimport \"testing\"\nfunc TestOpaque(t *testing.T){t.Fatal(\"must not execute\")}\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "baseline fixture")
	tree := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD^{tree}").Stdout)
	state := storage.StatePath(filepath.Join(repo, ".git"))
	if err := storage.Save(state, storage.Record{TreeHash: tree, Target: "all", VerifiedAt: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "leaf", "leaf.go"), "package leaf\nfunc Value() int {return 2}\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "untested change")
	res := runCLI(t, repo, 0, []string{"inspect", "--impact"})
	requireContains(t, res.Stdout, "FULL", "advisory full")
	requireContains(t, res.Stdout, "Current reverse-import candidates: 2", "native graph")
	requireContains(t, res.Stdout, "example.org/impact/consumer", "test-only dependency")
	requireContains(t, res.Stdout, "cross-process E2E", "opaque boundary")
	if strings.Contains(res.Stdout, "example.org/impact/e2e") {
		t.Fatal("opaque E2E must not be represented as import evidence")
	}
	after, err := os.ReadFile(state)
	if err != nil || string(before) != string(after) {
		t.Fatal("state modified")
	}
	if after := runGit(t, repo, "status", "--porcelain").Stdout; after != "" {
		t.Fatalf("repo changed: %q", after)
	}
	writeFile(t, filepath.Join(repo, "brand_new_test.go"), "package root\n")
	res = runCLI(t, repo, 0, []string{"inspect", "--impact"})
	requireContains(t, res.Stdout, "graph probe skipped", "unknown/untracked fallback")
	if err := os.Remove(filepath.Join(repo, "brand_new_test.go")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "README.md"), "changed resource")
	res = runCLI(t, repo, 0, []string{"inspect", "--impact"})
	requireContains(t, res.Stdout, "shared configuration or non-Go resource", "resource fallback")
	runGit(t, repo, "restore", "README.md")
	runGit(t, repo, "mv", "leaf/leaf.go", "leaf/renamed.go")
	res = runCLI(t, repo, 0, []string{"inspect", "--impact"})
	requireContains(t, res.Stdout, "graph probe skipped", "rename fallback")
}
