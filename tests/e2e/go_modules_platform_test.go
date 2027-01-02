package e2e

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoModulesPlatformFilterContract(t *testing.T) {
	e2eParallel(t)

	repo := initRepo(t, filepath.Join(t.TempDir(), "multi-go-platform"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/root\n\ngo 1.24\n")
	writeFile(t, filepath.Join(repo, "core", "core.go"), "package core\nfunc Value() int { return 42 }\n")
	writeFile(t, filepath.Join(repo, "core", "core_test.go"), "package core\nimport \"testing\"\nfunc TestValue(t *testing.T) { if Value() != 42 { t.Fatal() } }\n")
	writeFile(t, filepath.Join(repo, "platform-only", "go.mod"), "module example.com/platform-only\n\ngo 1.24\n")
	writeFile(t, filepath.Join(repo, "platform-only", "only_test.go"), "package only\nimport \"testing\"\nfunc TestPlan9Only(t *testing.T) { t.Fatal(\"plan9 only\") }\n")
	writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]

[[tests.go_modules]]
path = "platform-only"
platforms = ["plan9"]
reason = "Plan9-only UI"
`)
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed multi-module platform repo")

	env := goHermeticEnv()
	env["CI"] = ""
	env["GITHUB_ACTIONS"] = ""

	// 1. Cold bare run skips plan9 module and prints note + skipped_modules=1.
	first := runCLI(t, repo, 0, []string{"run"}, withEnv(env))
	requireContains(t, first.Stdout, "[NOTE] skipped go module(s): platform-only (Plan9-only UI; requires plan9", "first run note")
	requireContains(t, first.Stdout, "skipped_modules=1", "first run verified line")

	// 2. Second bare run reuses full cache and preserves transparency.
	second := runCLI(t, repo, 0, []string{"run"}, withEnv(env))
	requireContains(t, second.Stdout, "reused: all @ tree ", "second run reused")
	requireContains(t, second.Stdout, "[NOTE] skipped go module(s): platform-only (Plan9-only UI; requires plan9", "second run note")
	requireContains(t, second.Stdout, "skipped_modules=1", "second run reused line")

	// 3. Receipt renders skipped_modules in text, markdown, and JSON.
	recText := runCLI(t, repo, 0, []string{"receipt"}, withEnv(env))
	requireContains(t, recText.Stdout, "skipped_modules=1", "receipt text header")
	requireContains(t, recText.Stdout, "skipped_modules: platform-only (Plan9-only UI; requires plan9", "receipt text line")

	recMD := runCLI(t, repo, 0, []string{"receipt", "--markdown"}, withEnv(env))
	requireContains(t, recMD.Stdout, "| skipped modules | platform-only", "receipt markdown row")

	recJSON := runCLI(t, repo, 0, []string{"receipt", "--json"}, withEnv(env))
	var parsedReceipt struct {
		SkippedModules []struct {
			Path   string `json:"path"`
			Reason string `json:"reason"`
		} `json:"skipped_modules"`
	}
	if err := json.Unmarshal([]byte(recJSON.Stdout), &parsedReceipt); err != nil {
		t.Fatalf("parse receipt --json: %v\n%s", err, recJSON.Stdout)
	}
	if len(parsedReceipt.SkippedModules) != 1 || parsedReceipt.SkippedModules[0].Path != "platform-only" {
		t.Fatalf("receipt --json skipped_modules = %+v", parsedReceipt.SkippedModules)
	}

	// 4. Stop gate passes on clean verified tree.
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, withEnv(env))

	// 5. inspect --impact [--json] reports only active module and skipped_modules.
	impText := runCLI(t, repo, 0, []string{"inspect", "--impact"}, withEnv(env))
	requireContains(t, impText.Stdout, "Skipped modules: platform-only (Plan9-only UI; requires plan9", "inspect --impact text")

	impJSON := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"}, withEnv(env))
	var parsedImpact struct {
		Modules        []string `json:"modules"`
		SkippedModules []struct {
			Path   string `json:"path"`
			Reason string `json:"reason"`
		} `json:"skipped_modules"`
	}
	if err := json.Unmarshal([]byte(impJSON.Stdout), &parsedImpact); err != nil {
		t.Fatalf("parse inspect --impact --json: %v\n%s", err, impJSON.Stdout)
	}
	if len(parsedImpact.Modules) != 1 || parsedImpact.Modules[0] != "." || len(parsedImpact.SkippedModules) != 1 || parsedImpact.SkippedModules[0].Path != "platform-only" {
		t.Fatalf("inspect --impact --json got modules=%v skipped=%+v", parsedImpact.Modules, parsedImpact.SkippedModules)
	}

	// 6. inspect --schema documents [[tests.go_modules]].
	schema := runCLI(t, repo, 0, []string{"inspect", "--schema"}, withEnv(env))
	requireContains(t, schema.Stdout, "[[tests.go_modules]]", "inspect --schema")
	requireContains(t, schema.Stdout, "platforms", "inspect --schema platforms")

	// 7. Fail-closed: unmatched module path blocks with 2-line [BLOCK]/[NEXT].
	writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]

[[tests.go_modules]]
path = "nonexistent-module"
platforms = ["plan9"]
`)
	badPath := runCLI(t, repo, 1, []string{"run"}, withEnv(env))
	requireTwoLineBlock(t, badPath.Stderr)
	if !strings.Contains(badPath.Stderr, "does not match") {
		t.Fatalf("expected unmatched path reason, got:\n%s", badPath.Stderr)
	}

	// 8. Fail-closed: skipping every discovered module blocks.
	writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]

[[tests.go_modules]]
path = "."
platforms = ["plan9"]

[[tests.go_modules]]
path = "platform-only"
platforms = ["plan9"]
`)
	allSkip := runCLI(t, repo, 1, []string{"run"}, withEnv(env))
	requireTwoLineBlock(t, allSkip.Stderr)
	if !strings.Contains(allSkip.Stderr, "cannot verify zero modules") {
		t.Fatalf("expected zero-module reason, got:\n%s", allSkip.Stderr)
	}
}
