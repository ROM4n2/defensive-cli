package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeGoTest(t *testing.T, path, pkg, failure string) {
	t.Helper()
	statement := ""
	if failure != "" {
		statement = fmt.Sprintf("t.Fatal(%q)", failure)
	}
	writeFile(t, path, fmt.Sprintf(
		"package %s\n\nimport \"testing\"\n\nfunc TestFixture(t *testing.T) { %s }\n", pkg, statement))
}

func seedGoModules(t *testing.T, repo string) (string, string) {
	t.Helper()
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/demo\n\ngo 1.22\n")
	rootTest := filepath.Join(repo, "main_test.go")
	childTest := filepath.Join(repo, "internal", "memory", "nested", "nested_test.go")
	writeGoTest(t, rootTest, "demo", "root sentinel")
	writeGoTest(t, filepath.Join(repo, "internal", "memory", "store_test.go"), "memory", "")
	writeGoTest(t, childTest, "nested", "nested sentinel")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "seed Go packages with scope sentinels")
	return rootTest, childTest
}

func receiptState(t *testing.T, repo string) map[string]any {
	t.Helper()
	path := filepath.Join(repo, ".git", "dfs-state.json")
	var state map[string]any
	if err := json.Unmarshal(readFile(t, path), &state); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return state
}

func TestStopRejectsStaleReceiptAndReverification(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "receipt repo"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/receipt\n\ngo 1.22\n")
	writeFile(t, filepath.Join(repo, "value_test.go"), `package receipt

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestPositiveValue(t *testing.T) {
	raw, err := os.ReadFile("value.txt")
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || n <= 0 {
		t.Fatalf("value = %q, %v", raw, err)
	}
}
`)
	runGit(t, repo, "add", "go.mod", "value_test.go")
	runGit(t, repo, "commit", "-m", "set up the real test suite")

	env := goHermeticEnv()
	valuePath := filepath.Join(repo, "value.txt")
	stopArgs := []string{"check", "--mode", "stop"}
	writeFile(t, valuePath, "1\n")
	runOut := runCLI(t, repo, 0, []string{"run"}, withEnv(env))
	requireContains(t, runOut.Stdout, "verified: all @ tree ", "first run receipt line")
	runCLI(t, repo, 0, stopArgs, withEnv(env))

	writeFile(t, valuePath, "2\n")
	stale := runCLI(t, repo, 1, stopArgs, withEnv(env))
	requireTwoLineBlock(t, stale.Stderr)
	requireContains(t, stale.Stderr, "does not match the last verified tree", "stale block reason")
	requireContains(t, stale.Stderr, "[NEXT]", "stale block next marker")
	requireContains(t, stale.Stderr, "dfs-cli run", "stale block next command")

	rerun := runCLI(t, repo, 0, []string{"run"}, withEnv(env))
	requireContains(t, rerun.Stdout, "verified: all @ tree ", "reverified run receipt line")
	runCLI(t, repo, 0, stopArgs, withEnv(env))
}

func TestInstallKeepsLegacyHooksRunningOnRealCommits(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "hook migration repo"))
	hooks := filepath.Join(repo, ".githooks")
	writeExecFile(t, filepath.Join(hooks, "pre-commit"),
		"#!/usr/bin/env sh\n# repo-hook-version: 8\nexit 99\n")
	writeExecFile(t, filepath.Join(hooks, "pre-commit.adopted"),
		"#!/usr/bin/env sh\nprintf 'adopted\\n' > .git/adopted-ran\ntest ! -f .git/reject-commit\n")
	writeExecFile(t, filepath.Join(hooks, "commit-msg"),
		"#!/usr/bin/env sh\ncat \"$1\" > .git/forwarded-message\n")
	runGit(t, repo, "config", "core.hooksPath", ".githooks")

	pathEnv := prependPathEnv(filepath.Dir(candidatePath))
	runCLI(t, repo, 0, []string{"install"}, withEnv(pathEnv))
	runCLI(t, repo, 0, []string{"install"}, withEnv(pathEnv))
	hookBody := string(readFile(t, filepath.Join(repo, ".git", "dfs-hooks", "pre-commit")))
	requireContains(t, strings.ToLower(filepath.ToSlash(hookBody)),
		strings.ToLower(filepath.ToSlash(candidatePath)), "overlay hook candidate provenance")

	message := "exercise real installed hooks"
	writeFile(t, filepath.Join(repo, "example.txt"), "first change\n")
	runGit(t, repo, "add", "example.txt")
	runGitEnv(t, repo, 0, pathEnv, "commit", "-m", message)
	if got := strings.TrimSpace(string(readFile(t, filepath.Join(repo, ".git", "adopted-ran")))); got != "adopted" {
		t.Fatalf("adopted hook marker = %q, want %q", got, "adopted")
	}
	forwarded := filepath.Join(repo, ".git", "forwarded-message")
	if got := strings.TrimSpace(string(readFile(t, forwarded))); got != message {
		t.Fatalf("forwarded commit message = %q, want %q", got, message)
	}

	head := gitHead(t, repo)
	writeFile(t, filepath.Join(repo, ".git", "reject-commit"), "")
	writeFile(t, filepath.Join(repo, "example.txt"), "second change\n")
	runGit(t, repo, "add", "example.txt")
	veto := runGitEnv(t, repo, 1, pathEnv, "commit", "-m", "upstream hook vetoes this")
	if veto.Code != 1 {
		t.Fatalf("expected git exit 1 on veto, got %d", veto.Code)
	}
	if after := gitHead(t, repo); after != head {
		t.Fatalf("HEAD moved after vetoed commit: before=%s after=%s", head, after)
	}
}

func readHookCommand(t *testing.T, repo string) []string {
	t.Helper()
	var settings struct {
		Hooks struct {
			Stop []struct {
				Hooks []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"Stop"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(readFile(t, filepath.Join(repo, ".claude", "settings.json")), &settings); err != nil {
		t.Fatal(err)
	}
	if len(settings.Hooks.Stop) == 0 || len(settings.Hooks.Stop[0].Hooks) == 0 {
		t.Fatal("installed Claude Stop hook entry is missing")
	}
	fields := strings.Fields(settings.Hooks.Stop[0].Hooks[0].Command)
	if len(fields) < 2 || fields[0] != "dfs-cli" {
		t.Fatalf("unexpected Claude Stop command: %q", settings.Hooks.Stop[0].Hooks[0].Command)
	}
	return fields[1:]
}

func decodeHookJSON(t *testing.T, stdout string) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("decode hook JSON failed: %v\nstdout:\n%s", err, stdout)
	}
	return payload
}

func TestInstalledClaudeStopRetriesThenReportsBlocker(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "claude hook repo"))
	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\ncommand = [\"git\", \"--version\"]\n")
	runCLI(t, repo, 0, []string{"install", "--agent", "claude"},
		withEnv(prependPathEnv(filepath.Dir(candidatePath))))
	hookArgs := readHookCommand(t, repo)
	runGit(t, repo, "add", ".dfs.toml", ".claude/settings.json")
	runGitEnv(t, repo, 0, prependPathEnv(filepath.Dir(candidatePath)),
		"commit", "-m", "wire Claude Stop")

	if out := runCLI(t, repo, 0, hookArgs).Stdout; out != "" {
		t.Fatalf("clean Stop hook stdout = %q, want empty", out)
	}
	file := filepath.Join(repo, "value.txt")
	writeFile(t, file, "first tree\n")
	runCLI(t, repo, 0, []string{"run"})
	writeFile(t, file, "unverified tree\n")
	blocked := decodeHookJSON(t, runCLI(t, repo, 0, hookArgs).Stdout)
	if blocked["decision"] != "block" {
		t.Fatalf("hook decision = %v, want block", blocked["decision"])
	}
	reason, _ := blocked["reason"].(string)
	requireContains(t, reason, "does not match the last verified tree", "hook block reason")
	requireContains(t, reason, "attempt 1/3", "hook block attempt")

	runCLI(t, repo, 0, []string{"run"})
	if out := runCLI(t, repo, 0, hookArgs).Stdout; out != "" {
		t.Fatalf("Stop hook after reverify stdout = %q, want empty", out)
	}

	writeFile(t, file, "still unverified\n")
	for attempt := 1; attempt <= 2; attempt++ {
		payload := decodeHookJSON(t, runCLI(t, repo, 0, hookArgs).Stdout)
		if payload["decision"] != "block" {
			t.Fatalf("attempt %d decision = %v, want block", attempt, payload["decision"])
		}
		requireContains(t, fmt.Sprint(payload["reason"]), fmt.Sprintf("attempt %d/3", attempt), "attempt reason")
	}
	exhausted := decodeHookJSON(t, runCLI(t, repo, 0, hookArgs).Stdout)
	if exhausted["continue"] != false {
		t.Fatalf("exhausted continue = %v, want false", exhausted["continue"])
	}
	if _, ok := exhausted["decision"]; ok {
		t.Fatalf("exhausted payload must not contain decision key: %v", exhausted)
	}
	requireContains(t, fmt.Sprint(exhausted["stopReason"]), "3 consecutive blocks", "exhausted stopReason")
	if exhausted["systemMessage"] != exhausted["stopReason"] {
		t.Fatalf("systemMessage = %v, stopReason = %v", exhausted["systemMessage"], exhausted["stopReason"])
	}

	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[invalid\n")
	badConfig := decodeHookJSON(t, runCLI(t, repo, 0, hookArgs).Stdout)
	if badConfig["continue"] != false {
		t.Fatalf("bad config continue = %v, want false", badConfig["continue"])
	}
	requireContains(t, fmt.Sprint(badConfig["stopReason"]), "not valid TOML", "bad config stopReason")
}

func TestIndependentAcceptanceRejectsQuickOnlyAndStaleEvidence(t *testing.T) {
	e2eParallel(t)
	base := t.TempDir()
	builder := initRepo(t, filepath.Join(base, "builder repo"))
	env := goHermeticEnv()
	writeFile(t, filepath.Join(builder, ".dfs.toml"),
		"[tests]\ncommand = [\"go\", \"test\", \"-run\", \"^TestNonempty$\", \".\"]\n"+
			"acceptance_command = [\"go\", \"test\", \"-v\", \".\"]\n")
	writeFile(t, filepath.Join(builder, "go.mod"), "module example.com/candidate\n\ngo 1.22\n")
	writeFile(t, filepath.Join(builder, "labels.go"),
		"package candidate\n\nfunc label(items []string) string {\n\treturn items[0]\n}\n")
	writeFile(t, filepath.Join(builder, "quick_test.go"),
		"package candidate\n\nimport \"testing\"\n\nfunc TestNonempty(t *testing.T) {\n\tif label([]string{\"value\"}) != \"value\" {\n\t\tt.Fatal(\"unexpected value\")\n\t}\n}\n")
	writeFile(t, filepath.Join(builder, "contract_test.go"),
		"package candidate\n\nimport \"testing\"\n\nfunc TestEmpty(t *testing.T) {\n\tif label([]string{}) != \"empty\" {\n\t\tt.Fatal(\"empty slice must label as empty\")\n\t}\n}\n")
	runGit(t, builder, "add", ".")
	runGit(t, builder, "commit", "-m", "candidate with incomplete empty handling")
	candidateA := gitHead(t, builder)

	builderRun := runCLI(t, builder, 0, []string{"run"}, withEnv(env))
	requireContains(t, builderRun.Stdout, "verified: all @ tree ", "builder quick receipt")
	receiptPath := filepath.Join(builder, ".git", "dfs-state.json")
	if _, err := os.Stat(receiptPath); err != nil {
		t.Fatalf("builder receipt missing: %v", err)
	}

	verifier := filepath.Join(base, "verifier repo")
	runGit(t, base, "clone", "--no-local", builder, verifier)
	runGit(t, verifier, "checkout", "--detach", candidateA)
	if got := gitHead(t, verifier); got != candidateA {
		t.Fatalf("detached verifier HEAD = %s, want %s", got, candidateA)
	}
	if status := runGit(t, verifier, "status", "--porcelain").Stdout; status != "" {
		t.Fatalf("verifier status not clean: %q", status)
	}
	verifierReceipt := filepath.Join(verifier, ".git", "dfs-state.json")
	if _, err := os.Stat(verifierReceipt); !os.IsNotExist(err) {
		t.Fatalf("builder local receipt must not travel to clone, stat err = %v", err)
	}

	needsAcceptance := []string{"check", "--require-acceptance"}
	accept := []string{"run", "--acceptance"}
	quickInVerifier := runCLI(t, verifier, 0, []string{"run"}, withEnv(env))
	requireContains(t, quickInVerifier.Stdout, "verified: all @ tree ", "verifier quick receipt line")
	missing := runCLI(t, verifier, 1, needsAcceptance)
	requireTwoLineBlock(t, missing.Stderr)
	requireContains(t, missing.Stderr, "no acceptance receipt", "missing acceptance block")

	beforeFailed := readFile(t, verifierReceipt)
	failed := runCLI(t, verifier, 1, accept, withEnv(env))
	requireTwoLineBlock(t, failed.Stderr)
	requireContains(t, failed.Stdout, "--- FAIL: TestEmpty", "failed acceptance engine evidence")
	if afterFailed := readFile(t, verifierReceipt); string(afterFailed) != string(beforeFailed) {
		t.Fatalf("failed acceptance modified dfs-state.json:\nbefore=%s\nafter=%s", beforeFailed, afterFailed)
	}
	missingAgain := runCLI(t, verifier, 1, needsAcceptance)
	requireContains(t, missingAgain.Stderr, "no acceptance receipt", "post-failure acceptance block")

	runGit(t, verifier, "config", "user.name", "Test User")
	runGit(t, verifier, "config", "user.email", "test@example.invalid")
	writeFile(t, filepath.Join(verifier, "labels.go"),
		"package candidate\n\nfunc label(items []string) string {\n\tif len(items) == 0 {\n\t\treturn \"empty\"\n\t}\n\treturn items[0]\n}\n")
	runGit(t, verifier, "add", "labels.go")
	runGit(t, verifier, "commit", "-m", "handle empty items")
	candidateB := gitHead(t, verifier)
	if candidateB == candidateA {
		t.Fatal("fixed candidate commit did not change HEAD")
	}
	acceptedRun := runCLI(t, verifier, 0, accept, withEnv(env))
	requireContains(t, acceptedRun.Stdout, "--- PASS: TestNonempty", "acceptance quick case evidence")
	requireContains(t, acceptedRun.Stdout, "--- PASS: TestEmpty", "acceptance empty case evidence")
	runCLI(t, verifier, 0, needsAcceptance)

	writeFile(t, filepath.Join(verifier, "labels.go"),
		"package candidate\n\nfunc label(items []string) string {\n\tif len(items) == 0 {\n\t\treturn \"wrong\"\n\t}\n\treturn items[0]\n}\n")
	runGit(t, verifier, "add", "labels.go")
	runGit(t, verifier, "commit", "-m", "change the accepted behavior")
	if gitHead(t, verifier) == candidateB {
		t.Fatal("later behavior change did not change HEAD")
	}
	laterQuick := runCLI(t, verifier, 0, []string{"run"}, withEnv(env))
	requireContains(t, laterQuick.Stdout, "verified: all @ tree ", "later quick run receipt")
	staleAccept := runCLI(t, verifier, 1, needsAcceptance)
	requireTwoLineBlock(t, staleAccept.Stderr)
	requireContains(t, staleAccept.Stderr, "no acceptance receipt", "stale acceptance block")
}

func TestInstalledStructureDeltaReportsAddedFinding(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "structure repo"))
	writeFile(t, filepath.Join(repo, "old.py"), "def deferred():\n    pass\n")
	runGit(t, repo, "add", "old.py")
	runGit(t, repo, "commit", "-m", "record existing debt")
	base := gitHead(t, repo)
	command := []string{"check", "--mode", "ci", "--only", "structure", "--structure-base", base}
	runCLI(t, repo, 0, command)

	writeFile(t, filepath.Join(repo, "old.py"), "def deferred():\n    return 1\n")
	writeFile(t, filepath.Join(repo, "added.py"), "def pending():\n    pass\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "replace old debt with new debt")
	result := runCLI(t, repo, 1, command)
	requireContains(t, result.Stderr, "[STUB] added.py:1: pending()", "added stub finding")
	if strings.Contains(result.Stderr, "old.py") {
		t.Fatalf("delta structure output must not report baseline debt old.py:\n%s", result.Stderr)
	}
}

func TestGoTargetedRunNormalizesPathsAndPreservesFullReceipt(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "go e2e repo"))
	rootTest, childTest := seedGoModules(t, repo)
	writeFile(t, filepath.Join(repo, "dirty.txt"), "pending change\n")
	env := goHermeticEnv()
	stopArgs := []string{"check", "--mode", "stop"}
	receiptPath := filepath.Join(repo, ".git", "dfs-state.json")

	runCLI(t, repo, 0, []string{"run", "internal/memory"}, withEnv(env), withTimeout(180*time.Second))
	runCLI(t, repo, 0, []string{"run", `.\internal\memory\store_test.go`}, withEnv(env))
	nested := runCLI(t, repo, 1, []string{"run", "./internal/memory/..."}, withEnv(env))
	requireContains(t, nested.Stdout, "nested sentinel", "nested target failure")
	if strings.Contains(nested.Stdout, "root sentinel") {
		t.Fatalf("nested target must not run root package:\n%s", nested.Stdout)
	}
	fullRed := runCLI(t, repo, 1, []string{"run", "./..."}, withEnv(env), withTimeout(180*time.Second))
	requireContains(t, fullRed.Stdout, "nested sentinel", "full red nested failure")
	requireContains(t, fullRed.Stdout, "root sentinel", "full red root failure")
	outside := runCLI(t, repo, 1, []string{"run", "../outside"}, withEnv(env))
	requireTwoLineBlock(t, outside.Stderr)
	if _, err := os.Stat(receiptPath); !os.IsNotExist(err) {
		t.Fatalf("failed targeted runs must not write a receipt, stat err = %v", err)
	}

	blockedStop := runCLI(t, repo, 1, stopArgs, withEnv(env))
	requireTwoLineBlock(t, blockedStop.Stderr)
	blockedState := readFile(t, receiptPath)

	writeGoTest(t, rootTest, "demo", "")
	writeGoTest(t, childTest, "nested", "")
	runCLI(t, repo, 0, []string{"run", "./internal/memory/..."}, withEnv(env))
	if got := readFile(t, receiptPath); string(got) != string(blockedState) {
		t.Fatalf("targeted run overwrote blocked receipt state:\nbefore=%s\nafter=%s", blockedState, got)
	}
	runCLI(t, repo, 0, []string{"run"}, withEnv(env), withTimeout(180*time.Second))
	fullBytes := readFile(t, receiptPath)
	if target := receiptState(t, repo)["target"]; target != "all" {
		t.Fatalf("bare run receipt target = %v, want all", target)
	}
	runCLI(t, repo, 0, stopArgs, withEnv(env))

	runCLI(t, repo, 0, []string{"run", "internal/memory"}, withEnv(env))
	if got := readFile(t, receiptPath); string(got) != string(fullBytes) {
		t.Fatalf("targeted run overwrote full receipt:\nbefore=%s\nafter=%s", fullBytes, got)
	}
	runCLI(t, repo, 0, stopArgs, withEnv(env))

	writeFile(t, filepath.Join(repo, "dirty.txt"), "new change\n")
	runCLI(t, repo, 0, []string{"run", "./..."}, withEnv(env), withTimeout(180*time.Second))
	if target := receiptState(t, repo)["target"]; target != "./..." {
		t.Fatalf("./... run receipt target = %v, want ./...", target)
	}
	runCLI(t, repo, 0, stopArgs, withEnv(env))
}

func TestGoFullSuiteReuseWithBuiltCLI(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "reuse repo"))
	rootTest, childTest := seedGoModules(t, repo)
	writeGoTest(t, rootTest, "demo", "")
	writeGoTest(t, childTest, "nested", "")
	writeFile(t, filepath.Join(filepath.Dir(childTest), "go.mod"), "module example.com/child\ngo 1.22\n")
	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\nreuse_full = true\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "enable full reuse and seed Go modules")
	writeFile(t, filepath.Join(repo, "note.txt"), "initial uncommitted input\n")
	opts := []cliOption{
		withEnv(goHermeticEnv()),
		withUnset("CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"),
		withTimeout(180 * time.Second),
	}

	first := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, first.Stdout, "verified: all", "first full run scope")
	requireContains(t, first.Stdout, "example.com/child", "nested module executed evidence")
	receiptPath := filepath.Join(repo, ".git", "dfs-state.json")
	receipt := string(readFile(t, receiptPath))
	requireContains(t, receipt, `"source": "executed"`, "first run records executed provenance")
	requireContains(t, receipt, `"runner": "go"`, "first run records go runner")

	cached := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, cached.Stdout, "reused: all", "cached run scope")
	requireContains(t, cached.Stdout, "not rerun", "cached not-rerun notice")
	after := string(readFile(t, receiptPath))
	var beforeRec, afterRec map[string]any
	if err := json.Unmarshal([]byte(receipt), &beforeRec); err != nil {
		t.Fatalf("parse before receipt: %v", err)
	}
	if err := json.Unmarshal([]byte(after), &afterRec); err != nil {
		t.Fatalf("parse after receipt: %v", err)
	}
	for _, key := range []string{"tree_hash", "target", "verified_at", "runner"} {
		if beforeRec[key] != afterRec[key] {
			t.Fatalf("reused run changed %s: before=%v after=%v", key, beforeRec[key], afterRec[key])
		}
	}
	if afterRec["source"] != "reused" {
		t.Fatalf("reused run must record source=reused, got:\n%s", after)
	}
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, opts...)

	writeFile(t, filepath.Join(repo, "note.txt"), "uncommitted input\n")
	changed := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, changed.Stdout, "verified: all", "invalidated reuse run scope")
	fresh := runCLI(t, repo, 0, []string{"run", "--fresh"}, opts...)
	requireContains(t, fresh.Stdout, "verified: all", "fresh run scope")
}
