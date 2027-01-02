package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestImpactReportUsesVerifiedTreeAndNativeTestImports(t *testing.T) {
	e2eParallel(t)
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

func TestInspectImpactUnifiedMultiModuleAndJSON(t *testing.T) {
	e2eParallel(t)
	opts := []cliOption{withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...), withTimeout(180 * time.Second)}

	type impactPayload struct {
		SchemaVersion     int      `json:"schema_version"`
		ReadOnly          bool     `json:"read_only"`
		Advisory          bool     `json:"advisory"`
		Adapter           string   `json:"adapter"`
		Mode              string   `json:"mode"`
		Decision          string   `json:"decision"`
		BaselineSource    string   `json:"baseline_source"`
		BaselineTree      string   `json:"baseline_tree"`
		CurrentTree       string   `json:"current_tree"`
		Modules           []string `json:"modules"`
		ChangedFilesCount int      `json:"changed_files_count"`
		TotalTestable     int      `json:"total_testable"`
		SelectedCount     int      `json:"selected_count"`
		RunCount          int      `json:"run_count"`
		ReuseCount        int      `json:"reuse_count"`
		MatchedTriggers   []string `json:"matched_triggers"`
		Units             []struct {
			ID        string `json:"id"`
			ModuleDir string `json:"module_dir"`
			Action    string `json:"action"`
			Cacheable bool   `json:"cacheable"`
			Reason    string `json:"reason"`
		} `json:"units"`
		UnitsTruncated bool   `json:"units_truncated"`
		FallbackReason string `json:"fallback_reason"`
	}

	readImpactJSON := func(t *testing.T, repo string) impactPayload {
		t.Helper()
		objsBefore := listObjectFiles(t, repo)
		res := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"}, opts...)
		objsAfter := listObjectFiles(t, repo)
		if strings.Join(objsBefore, "\n") != strings.Join(objsAfter, "\n") {
			t.Fatalf("inspect --impact --json wrote to .git/objects/\nbefore: %v\nafter:  %v", objsBefore, objsAfter)
		}
		if res.Stderr != "" || strings.Contains(res.Stdout, "[NEXT]") || strings.Contains(res.Stdout, repo) {
			t.Fatalf("unexpected inspect --impact --json output: out=%q err=%q", res.Stdout, res.Stderr)
		}
		var payload impactPayload
		if err := json.Unmarshal([]byte(res.Stdout), &payload); err != nil {
			t.Fatalf("invalid impact JSON: %v\n%s", err, res.Stdout)
		}
		if payload.SchemaVersion != 1 || !payload.ReadOnly || !payload.Advisory || payload.Modules == nil || payload.MatchedTriggers == nil || payload.Units == nil {
			t.Fatalf("unexpected JSON envelope: %+v", payload)
		}
		return payload
	}

	repo := initRepo(t, filepath.Join(t.TempDir(), "mm-impact"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/root\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repo, "pkg", "a", "a.go"), "package a\nfunc Val() int { return 1 }\n")
	writeFile(t, filepath.Join(repo, "pkg", "a", "a_test.go"), "package a\nimport \"testing\"\nfunc TestA(t *testing.T) { if Val() != 1 { t.Fatal() } }\n")
	writeFile(t, filepath.Join(repo, "e2e", "e2e_test.go"), "package e2e\nimport (\n\t\"os/exec\"\n\t\"testing\"\n)\nfunc TestE2E(t *testing.T) { _ = exec.Command(\"true\") }\n")
	writeFile(t, filepath.Join(repo, "ui-app", "go.mod"), "module example.com/ui\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repo, "ui-app", "view.go"), "package ui\nfunc Title() string { return \"v1\" }\n")
	writeFile(t, filepath.Join(repo, "ui-app", "view_test.go"), "package ui\nimport \"testing\"\nfunc TestTitle(t *testing.T) { if Title() == \"\" { t.Fatal() } }\n")
	writeFile(t, filepath.Join(repo, "README.md"), "# multi-module\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed")

	// Before first run: none -> fallback.
	cold := readImpactJSON(t, repo)
	if cold.Decision != "fallback" || cold.BaselineSource != "none" || strings.Join(cold.Modules, ",") != ".,ui-app" {
		t.Fatalf("unexpected cold impact payload: %+v", cold)
	}

	// Establish baseline with bare run.
	runCLI(t, repo, 0, []string{"run"}, opts...)

	// Clean tree -> reuse_full.
	clean := readImpactJSON(t, repo)
	if clean.Decision != "reuse_full" || clean.Mode != "auto" || clean.BaselineSource != "impact_baseline" {
		t.Fatalf("unexpected clean impact payload: %+v", clean)
	}

	// Edit ui-app/view.go -> module-scoped impact executes ui-app only (root e2e excluded).
	writeFile(t, filepath.Join(repo, "ui-app", "view.go"), "package ui\nfunc Title() string { return \"v2\" }\n")
	execPlan := readImpactJSON(t, repo)
	if execPlan.Decision != "impact" || execPlan.SelectedCount != 1 || execPlan.RunCount != 1 || execPlan.ReuseCount != 0 {
		t.Fatalf("unexpected execute impact payload: %+v", execPlan)
	}
	if execPlan.Units[0].ModuleDir != "ui-app" || execPlan.Units[0].Action != "execute" {
		t.Fatalf("unexpected execute unit: %+v", execPlan.Units[0])
	}

	// Run impact selection -> preview now reports reuse.
	runCLI(t, repo, 0, []string{"run"}, opts...)
	reusePlan := readImpactJSON(t, repo)
	if reusePlan.Decision != "impact" || reusePlan.SelectedCount != 1 || reusePlan.RunCount != 0 || reusePlan.ReuseCount != 1 || reusePlan.Units[0].Action != "reuse" {
		t.Fatalf("unexpected reuse impact payload: %+v", reusePlan)
	}

	// Edit non-Go file -> fallback.
	writeFile(t, filepath.Join(repo, "README.md"), "# changed\n")
	fb := readImpactJSON(t, repo)
	if fb.Decision != "fallback" || len(fb.Units) != 0 {
		t.Fatalf("unexpected non-Go fallback payload: %+v", fb)
	}

	// Non-Go repo (Python) -> exit 0 fallback.
	pyRepo := initRepo(t, filepath.Join(t.TempDir(), "py-impact"))
	writeFile(t, filepath.Join(pyRepo, "pyproject.toml"), "[tool.pytest.ini_options]\n")
	writeFile(t, filepath.Join(pyRepo, "test_a.py"), "def test_a(): pass\n")
	py := readImpactJSON(t, pyRepo)
	if py.Adapter != "pytest" || py.Decision != "fallback" {
		t.Fatalf("unexpected pytest payload: %+v", py)
	}

	// Broken .dfs.toml -> exit 1, empty stdout, 2-line [BLOCK]/[NEXT] on stderr, no leak.
	badRepo := initRepo(t, filepath.Join(t.TempDir(), "bad-impact"))
	writeFile(t, filepath.Join(badRepo, ".dfs.toml"), "[tests]\nsynthetic_secret_key = true\n")
	bad := runCLI(t, badRepo, 1, []string{"inspect", "--impact", "--json"}, opts...)
	if bad.Stdout != "" || strings.Contains(bad.Stderr, "synthetic_secret_key") {
		t.Fatalf("broken config leaked or wrote stdout: out=%q err=%q", bad.Stdout, bad.Stderr)
	}
	requireTwoLineBlock(t, bad.Stderr)
}
