package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/internal/receipt"
	"github.com/ROM4n2/defensive-cli/internal/storage"
)

const stubVitestJS = `
const fs = require("fs");
const path = require("path");
const args = process.argv.slice(2);
const root = process.cwd();

function allTests() {
  return ["src/a.test.ts", "src/b.test.ts", "src/c.test.ts", "src/d.test.ts"];
}

function getOpt(name) {
  const prefix = name + "=";
  for (let i = 0; i < args.length; i++) {
    if (args[i].startsWith(prefix)) return args[i].slice(prefix.length);
    if (args[i] === name && i + 1 < args.length) return args[i + 1];
  }
  return "";
}

if (args[0] === "list") {
  const relIdx = args.indexOf("--related");
  if (relIdx === -1) {
    console.log(JSON.stringify(allTests().map(f => ({ file: f }))));
    process.exit(0);
  }
  const changed = args.slice(relIdx + 1);
  const out = [];
  for (const c of changed) {
    const norm = c.replace(/\\/g, "/");
    if (norm === "src/a.ts") out.push({ file: "src/a.test.ts" });
    if (norm === "src/b.ts") out.push({ file: "src/b.test.ts" });
    if (norm === "src/concurrent.ts") out.push({ file: "src/c.test.ts" });
  }
  console.log(JSON.stringify(out));
  process.exit(0);
}

if (args[0] === "run") {
  const mode = process.env.STUB_NODE_MODE || "";
  if (process.env.NODE_ENV === "fail-env") {
    console.error("NODE_ENV forced failure");
    process.exit(1);
  }
  const outputFile = getOpt("--outputFile");
  const files = args.slice(1).filter(a => !a.startsWith("-") && a.endsWith(".ts"));
  const runFiles = files.length > 0 ? files : allTests();

  if (mode === "concurrent-edit") {
    fs.writeFileSync(path.join(root, "src/b.ts"), "// concurrent\nexport const b = 99;\n");
  }
  if (mode === "fail") {
    if (outputFile) {
      fs.writeFileSync(outputFile, JSON.stringify({
        success: false,
        numPassedTests: 0,
        numFailedTests: 1,
        numFailedTestSuites: 1,
        testResults: runFiles.map(f => ({
          name: f,
          status: "failed",
          assertionResults: [{ status: "failed" }],
        })),
      }));
    }
    console.error("FAIL " + runFiles.join(", "));
    process.exit(1);
  }
  if (mode === "missing-report") {
    console.log("Tests 1 passed (1)");
    process.exit(0);
  }
  if (mode === "zero-tests") {
    if (outputFile) {
      fs.writeFileSync(outputFile, JSON.stringify({
        success: true,
        numPassedTests: 0,
        numFailedTests: 0,
        testResults: runFiles.map(f => ({
          name: f,
          status: "passed",
          assertionResults: [],
        })),
      }));
    }
    console.log("Tests 0 passed (0)");
    process.exit(0);
  }
  if (outputFile) {
    fs.writeFileSync(outputFile, JSON.stringify({
      success: true,
      numPassedTests: runFiles.length,
      numFailedTests: 0,
      numFailedTestSuites: 0,
      testResults: runFiles.map(f => ({
        name: f,
        status: "passed",
        assertionResults: [{ status: "passed" }],
      })),
    }));
  }
  console.log("Tests " + runFiles.length + " passed (" + runFiles.length + ")");
  process.exit(0);
}
console.error("unknown stub args:", args);
process.exit(2);
`

func initNodeImpactRepo(t *testing.T, tomlBody, pkgJSON string) string {
	t.Helper()
	repo := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+cfg)
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Node Impact Test")
	runGit("config", "user.email", "node@example.invalid")
	runGit("config", "commit.gpgsign", "false")

	files := map[string]string{
		".gitignore":                          "node_modules/\n",
		".dfs.toml":                           tomlBody,
		"package.json":                        pkgJSON,
		"src/a.ts":                            "export const a = 1;\n",
		"src/a.test.ts":                       "// test a\n",
		"src/b.ts":                            "export const b = 2;\n",
		"src/b.test.ts":                       "// test b\n",
		"src/c.ts":                            "export const c = 3;\n",
		"src/c.test.ts":                       "// test c\n",
		"src/d.ts":                            "export const d = 4;\n",
		"src/d.test.ts":                       "// test d\n",
		"node_modules/vitest/package.json":    `{"name":"vitest","version":"2.1.4","bin":{"vitest":"./vitest.js"}}`,
		"node_modules/vitest/vitest.js":       stubVitestJS,
	}
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", "-A")
	runGit("commit", "-qm", "seed")
	return repo
}

func assertNoEphemeralReports(t *testing.T, gitDir string) {
	t.Helper()
	entries, err := os.ReadDir(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "dfs-impact-report-") {
			t.Fatalf("leaked ephemeral JSON report in git-dir: %s", entry.Name())
		}
	}
}

const nodeVitestTOML = `
[tests]
command = ["node", "node_modules/vitest/vitest.js", "run"]

[tests.impact]
enabled = true
max_affected_ratio = 0.6

[tests.cache]
env_keys = []
max_full_entries = 4
`

const nodeVitestPkgJSON = `{"name":"fixture","scripts":{"test":"vitest run"},"devDependencies":{"vitest":"^2.1.4"}}`

func TestNodeImpactLifecycleBaselineLRUGreenAndEnvSwitch(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("STUB_NODE_MODE", "")
	t.Setenv("NODE_ENV", "test")
	repo := initNodeImpactRepo(t, nodeVitestTOML, nodeVitestPkgJSON)
	gd := impactGitDir(t, repo)

	// 1. Cold full run persists Vitest baseline and FullEntries.
	cold := Run(Options{ExplicitCwd: repo})
	if cold.ExitCode != 0 || cold.Kind != KindVerified || cold.Scope != "all" {
		t.Fatalf("cold run = %+v", cold)
	}
	if cold.Source != receipt.ProvenanceExecuted || !cold.ImpactFallback {
		t.Fatalf("cold provenance = %+v", cold)
	}
	base, ok := storage.LoadImpactBaseline(storage.ImpactBaselinePath(gd))
	if !ok || base.Adapter != "vitest" || base.TotalTestable != 4 || len(base.TestFiles) != 4 {
		t.Fatalf("invalid node baseline: ok=%v base=%+v", ok, base)
	}

	// 2. Same tree & env hits full-tree LRU cache (source: reused).
	hit := Run(Options{ExplicitCwd: repo})
	if hit.ExitCode != 0 || hit.Kind != KindReused || hit.Source != receipt.ProvenanceReused {
		t.Fatalf("expected full LRU hit, got %+v", hit)
	}

	// 3. NODE_ENV switch MUST miss cache even with env_keys = [] (#103) and revoke on failure.
	t.Setenv("NODE_ENV", "fail-env")
	envFail := Run(Options{ExplicitCwd: repo})
	if envFail.ExitCode == 0 || envFail.Kind != KindBlocked {
		t.Fatalf("expected failure on NODE_ENV=fail-env, got %+v", envFail)
	}
	uc, ok := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if !ok || len(uc.FullEntries) != 0 {
		t.Fatalf("failed NODE_ENV run must evict FullEntries: ok=%v uc=%+v", ok, uc)
	}
	t.Setenv("NODE_ENV", "test")

	// 4. Edit src/a.ts -> impact selects src/a.test.ts (1/4), source: executed, no UnitProof written.
	scopedWrite(t, repo, "src/a.ts", "export const a = 2;\n")
	imp := Run(Options{ExplicitCwd: repo})
	if imp.ExitCode != 0 || imp.Kind != KindVerified || imp.Scope != "impact:1/4" {
		t.Fatalf("impact run = %+v", imp)
	}
	if imp.Source != receipt.ProvenanceExecuted || imp.BaselineTree != cold.TreeHash {
		t.Fatalf("impact provenance = source:%q base:%s want executed/%s", imp.Source, imp.BaselineTree, cold.TreeHash)
	}
	if imp.ImpactSummary == nil || imp.ImpactSummary.Ran != 1 || imp.ImpactSummary.Reused != 0 || imp.ImpactSummary.Total != 4 {
		t.Fatalf("impact summary = %+v", imp.ImpactSummary)
	}
	ucAfter, _ := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if len(ucAfter.UnitProofs) != 0 {
		t.Fatalf("node impact adapter must never store UnitProofs (ADR-0007): %+v", ucAfter.UnitProofs)
	}
	assertNoEphemeralReports(t, gd)
}

func TestNodeImpactAdapterMismatchAndFailureEvidenceCleanup(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("STUB_NODE_MODE", "")
	t.Setenv("NODE_ENV", "test")

	// Explicit adapter mismatch falls back cleanly to full run with [NOTE].
	mismatchTOML := strings.Replace(nodeVitestTOML, "enabled = true", "enabled = true\nadapter = \"jest\"", 1)
	mismatchRepo := initNodeImpactRepo(t, mismatchTOML, nodeVitestPkgJSON)
	mm := Run(Options{ExplicitCwd: mismatchRepo})
	if mm.ExitCode != 0 || mm.Scope != "all" || !mm.ImpactFallback || !strings.Contains(mm.Notice, "disagrees") {
		t.Fatalf("adapter mismatch = %+v", mm)
	}

	// Failure, zero-test, missing report, cancel, concurrent edit all fail closed and clean up temp reports.
	repo := initNodeImpactRepo(t, nodeVitestTOML, nodeVitestPkgJSON)
	gd := impactGitDir(t, repo)
	if cold := Run(Options{ExplicitCwd: repo}); cold.ExitCode != 0 {
		t.Fatalf("cold failed: %+v", cold)
	}
	scopedWrite(t, repo, "src/a.ts", "export const a = 10;\n")

	// Missing report (#104)
	t.Setenv("STUB_NODE_MODE", "missing-report")
	miss := Run(Options{ExplicitCwd: repo})
	if miss.ExitCode == 0 || !strings.Contains(miss.Reason, "zero test") {
		t.Fatalf("missing report must block #104: %+v", miss)
	}
	assertNoEphemeralReports(t, gd)

	// Zero tests (#104)
	t.Setenv("STUB_NODE_MODE", "zero-tests")
	zero := Run(Options{ExplicitCwd: repo})
	if zero.ExitCode == 0 || !strings.Contains(zero.Reason, "zero test") {
		t.Fatalf("zero tests must block #104: %+v", zero)
	}
	assertNoEphemeralReports(t, gd)

	// Failed impact run records src/a.test.ts in LastFailedUnits.
	t.Setenv("STUB_NODE_MODE", "fail")
	failRes := Run(Options{ExplicitCwd: repo})
	if failRes.ExitCode == 0 {
		t.Fatalf("expected failure: %+v", failRes)
	}
	uc, _ := storage.LoadUnitCache(storage.UnitCachePath(gd))
	found := false
	for _, id := range uc.LastFailedUnits {
		if id == "src/a.test.ts" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected src/a.test.ts in LastFailedUnits: %+v", uc.LastFailedUnits)
	}
	assertNoEphemeralReports(t, gd)

	// Next passing run editing src/b.ts MUST also rerun last-failed src/a.test.ts (2/4).
	t.Setenv("STUB_NODE_MODE", "")
	scopedWrite(t, repo, "src/b.ts", "export const b = 20;\n")
	rerun := Run(Options{ExplicitCwd: repo})
	if rerun.ExitCode != 0 || rerun.Scope != "impact:2/4" {
		t.Fatalf("expected src/a.test.ts + src/b.test.ts rerun (2/4), got %+v", rerun)
	}
	ucCleared, _ := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if len(ucCleared.LastFailedUnits) != 0 {
		t.Fatalf("passing rerun should clear LastFailedUnits: %+v", ucCleared.LastFailedUnits)
	}

	// Pre-canceled context refuses receipt and cleans up.
	scopedWrite(t, repo, "src/a.ts", "export const a = 30;\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := Run(Options{ExplicitCwd: repo, Context: ctx})
	if canceled.ExitCode == 0 {
		t.Fatalf("canceled must block: %+v", canceled)
	}
	assertNoEphemeralReports(t, gd)

	// Concurrent edit during test run refuses receipt.
	t.Setenv("STUB_NODE_MODE", "concurrent-edit")
	scopedWrite(t, repo, "src/concurrent.ts", "export const c = 1;\n")
	conc := Run(Options{ExplicitCwd: repo})
	if conc.ExitCode == 0 || !strings.Contains(conc.Reason, "worktree changed") {
		t.Fatalf("concurrent edit must refuse receipt: %+v", conc)
	}
	assertNoEphemeralReports(t, gd)
}
