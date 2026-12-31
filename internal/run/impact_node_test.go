package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

const stubVitestNodeESM = `
import path from "node:path";

export async function createVitest(mode, opts) {
  if (mode !== "test") throw new Error("expected mode 'test', got " + mode);
  if (!opts || opts.watch !== false || opts.run !== true) {
    throw new Error("expected watch:false, run:true, got " + JSON.stringify(opts));
  }
  if (Object.prototype.hasOwnProperty.call(opts, "changed")) {
    throw new Error("must not pass --changed / opts.changed");
  }
  if (process.env.VITEST !== "true" || process.env.TEST !== "true") {
    throw new Error("expected VITEST=true and TEST=true during createVitest probe");
  }
  const cwd = process.cwd();
  const customRoot = process.env.STUB_VITEST_ROOT ? path.join(cwd, process.env.STUB_VITEST_ROOT) : cwd;
  const all = process.env.STUB_VITEST_ROOT
    ? ["web/src/a.test.ts", "web/src/b.test.ts", "web/src/c.test.ts", "web/src/d.test.ts"]
    : ["src/a.test.ts", "src/b.test.ts", "src/c.test.ts", "src/d.test.ts"];
  return {
    async getRelevantTestSpecifications() {
      if (!opts.related || opts.related.length === 0) {
        return all.map((f) => ({ moduleId: path.join(cwd, f) }));
      }
      const out = [];
      for (const c of opts.related) {
        if (!path.isAbsolute(c)) {
          throw new Error("expected absolute opts.related entry, got " + c);
        }
        // Mirror real Vitest resolveConfig.ts: resolve(resolved.root, file)
        const resolved = path.resolve(customRoot, c);
        const norm = path.relative(cwd, resolved).replace(/\\/g, "/");
        if (norm === "src/a.ts") out.push({ moduleId: path.join(cwd, "src/a.test.ts") });
        if (norm === "src/b.ts") out.push({ moduleId: path.join(cwd, "src/b.test.ts") });
        if (norm === "src/concurrent.ts") out.push({ moduleId: path.join(cwd, "src/c.test.ts") });
        if (norm === "web/src/b.ts") out.push({ moduleId: path.join(cwd, "web/src/b.test.ts") });
      }
      return out;
    },
    async close() {},
  };
}
`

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
  console.error("vitest list must not be invoked with --related");
  process.exit(9);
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
  if (mode === "zero-full") {
    console.log("No test files found");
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
		".gitignore":                        "node_modules/\n",
		".dfs.toml":                         tomlBody,
		"package.json":                      pkgJSON,
		"src/a.ts":                          "export const a = 1;\n",
		"src/a.test.ts":                     "// test a\n",
		"src/b.ts":                          "export const b = 2;\n",
		"src/b.test.ts":                     "// test b\n",
		"src/c.ts":                          "export const c = 3;\n",
		"src/c.test.ts":                     "// test c\n",
		"src/d.ts":                          "export const d = 4;\n",
		"src/d.test.ts":                     "// test d\n",
		"node_modules/vitest/package.json":  `{"name":"vitest","version":"3.2.4","bin":{"vitest":"./vitest.js"},"exports":{"./node":{"types":"./dist/node.d.ts","default":"./dist/node.js"}}}`,
		"node_modules/vitest/vitest.js":     stubVitestJS,
		"node_modules/vitest/dist/node.js":  stubVitestNodeESM,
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
		if strings.HasPrefix(entry.Name(), "dfs-impact-report-") || strings.HasPrefix(entry.Name(), "dfs-vitest-list-") {
			t.Fatalf("leaked ephemeral temp file in git-dir: %s", entry.Name())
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

	// 1. Cold full run persists Vitest baseline (via vitest/node createVitest) and FullEntries.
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

	// 4. Per #113/#117, after a failure the next bare run must rebuild a full baseline first.
	recovery := Run(Options{ExplicitCwd: repo})
	if recovery.ExitCode != 0 || recovery.Kind != KindVerified || recovery.Scope != "all" || !recovery.ImpactFallback {
		t.Fatalf("post-failure recovery run must rebuild full baseline (#113/#117): %+v", recovery)
	}

	// 5. Edit src/a.ts -> impact selects src/a.test.ts (1/4), source: executed, no UnitProof written.
	scopedWrite(t, repo, "src/a.ts", "export const a = 2;\n")
	imp := Run(Options{ExplicitCwd: repo})
	if imp.ExitCode != 0 || imp.Kind != KindVerified || imp.Scope != "impact:1/4" {
		t.Fatalf("impact run = %+v", imp)
	}
	if imp.Source != receipt.ProvenanceExecuted || imp.BaselineTree != recovery.TreeHash {
		t.Fatalf("impact provenance = source:%q base:%s want executed/%s", imp.Source, imp.BaselineTree, recovery.TreeHash)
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

	// Failed impact run records src/a.test.ts in LastFailedUnits and retires baseline (#113).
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
	if _, ok := storage.LoadImpactBaseline(storage.ImpactBaselinePath(gd)); ok {
		t.Fatal("failed impact run must retire baseline (#113)")
	}
	assertNoEphemeralReports(t, gd)

	// Per #113/#117, next bare run forces full recovery and clears LastFailedUnits.
	t.Setenv("STUB_NODE_MODE", "")
	recovery := Run(Options{ExplicitCwd: repo})
	if recovery.ExitCode != 0 || recovery.Scope != "all" || !recovery.ImpactFallback {
		t.Fatalf("expected post-failure full recovery (#113/#117), got %+v", recovery)
	}
	ucCleared, _ := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if len(ucCleared.LastFailedUnits) != 0 {
		t.Fatalf("passing full recovery should clear LastFailedUnits: %+v", ucCleared.LastFailedUnits)
	}

	// With a valid baseline and recorded LastFailedUnits hint, editing src/b.ts MUST also rerun src/a.test.ts (2/4).
	ucSeed := ucCleared
	ucSeed.LastFailedUnits = []string{"src/a.test.ts"}
	if err := storage.SaveUnitCache(storage.UnitCachePath(gd), ucSeed); err != nil {
		t.Fatal(err)
	}
	scopedWrite(t, repo, "src/b.ts", "export const b = 20;\n")
	rerun := Run(Options{ExplicitCwd: repo})
	if rerun.ExitCode != 0 || rerun.Scope != "impact:2/4" {
		t.Fatalf("expected src/a.test.ts + src/b.test.ts rerun (2/4), got %+v", rerun)
	}
	ucAfterRerun, _ := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if len(ucAfterRerun.LastFailedUnits) != 0 {
		t.Fatalf("passing rerun should clear LastFailedUnits: %+v", ucAfterRerun.LastFailedUnits)
	}

	// Pre-canceled context refuses receipt and cleans up without misreporting toolchain failure.
	scopedWrite(t, repo, "src/a.ts", "export const a = 30;\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := Run(Options{ExplicitCwd: repo, Context: ctx})
	if canceled.ExitCode == 0 || !strings.Contains(canceled.Reason, "canceled") {
		t.Fatalf("canceled must block with canceled reason: %+v", canceled)
	}
	assertNoEphemeralReports(t, gd)

	// Clear the #117 scope barrier via full recovery so concurrent-edit runs through impact mode.
	if rec2 := Run(Options{ExplicitCwd: repo}); rec2.ExitCode != 0 {
		t.Fatalf("recovery before concurrent-edit failed: %+v", rec2)
	}

	// Concurrent edit during test run refuses receipt.
	t.Setenv("STUB_NODE_MODE", "concurrent-edit")
	scopedWrite(t, repo, "src/concurrent.ts", "export const c = 1;\n")
	conc := Run(Options{ExplicitCwd: repo})
	if conc.ExitCode == 0 || !strings.Contains(conc.Reason, "worktree changed") {
		t.Fatalf("concurrent edit must refuse receipt: %+v", conc)
	}
	assertNoEphemeralReports(t, gd)
}

func TestNodeImpactMixedRepoAdaptersAndDisqualifiedCaching(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("STUB_NODE_MODE", "")
	t.Setenv("NODE_ENV", "test")

	// 1. Mixed repo (go.mod + package.json) with adapter="auto" falls back with [NOTE].
	mixedAuto := initNodeImpactRepo(t, nodeVitestTOML, nodeVitestPkgJSON)
	scopedWrite(t, mixedAuto, "go.mod", "module example.com/mixed\n\ngo 1.26\n")
	autoRes := Run(Options{ExplicitCwd: mixedAuto})
	if autoRes.ExitCode != 0 || autoRes.Scope != "all" || !autoRes.ImpactFallback || !strings.Contains(autoRes.Notice, "mixed repository") {
		t.Fatalf("mixed auto repo must fall back cleanly: %+v", autoRes)
	}

	// 2. Mixed repo with adapter="go" + Node command falls back without entering Go cache.
	goAdapterTOML := strings.Replace(nodeVitestTOML, "enabled = true", "enabled = true\nadapter = \"go\"", 1)
	mixedGo := initNodeImpactRepo(t, goAdapterTOML, nodeVitestPkgJSON)
	scopedWrite(t, mixedGo, "go.mod", "module example.com/mixed\n\ngo 1.26\n")
	goRes := Run(Options{ExplicitCwd: mixedGo})
	if goRes.ExitCode != 0 || goRes.Scope != "all" || !goRes.ImpactFallback || !strings.Contains(goRes.Notice, `adapter "go"`) {
		t.Fatalf("adapter=go with node command must fall back without Go cache: %+v", goRes)
	}
	if _, ok := storage.LoadUnitCache(storage.UnitCachePath(impactGitDir(t, mixedGo))); ok {
		t.Fatal("adapter=go mismatch must not write unit cache")
	}

	// 3. Explicit adapter="pytest" falls back with [NOTE].
	pytestTOML := strings.Replace(nodeVitestTOML, "enabled = true", "enabled = true\nadapter = \"pytest\"", 1)
	pyRepo := initNodeImpactRepo(t, pytestTOML, nodeVitestPkgJSON)
	pyRes := Run(Options{ExplicitCwd: pyRepo})
	if pyRes.ExitCode != 0 || pyRes.Scope != "all" || !pyRes.ImpactFallback || !strings.Contains(pyRes.Notice, "pytest") {
		t.Fatalf("adapter=pytest must emit fallback notice: %+v", pyRes)
	}

	// 4. Disqualified command (--shard=1/2) must NOT populate FullEntries.
	shardTOML := strings.Replace(nodeVitestTOML, `"run"]`, `"run", "--shard=1/2"]`, 1)
	shardRepo := initNodeImpactRepo(t, shardTOML, nodeVitestPkgJSON)
	shardRes := Run(Options{ExplicitCwd: shardRepo})
	if shardRes.ExitCode != 0 || shardRes.Scope != "all" || !shardRes.ImpactFallback {
		t.Fatalf("shard run should fall back full: %+v", shardRes)
	}
	if uc, ok := storage.LoadUnitCache(storage.UnitCachePath(impactGitDir(t, shardRepo))); ok && len(uc.FullEntries) > 0 {
		t.Fatalf("disqualified partial command must never write FullEntries: %+v", uc.FullEntries)
	}

	// 5. Compound script with pretest lifecycle must fall back and never cache FullEntries.
	pretestPkg := `{"name":"fixture","scripts":{"pretest":"echo seed","test":"vitest run && echo ok"},"devDependencies":{"vitest":"^2.1.4"}}`
	pretestRepo := initNodeImpactRepo(t, nodeVitestTOML, pretestPkg)
	preRes := Run(Options{ExplicitCwd: pretestRepo})
	if preRes.ExitCode != 0 || !preRes.ImpactFallback || !strings.Contains(preRes.Notice, "pretest") {
		t.Fatalf("pretest lifecycle must fall back: %+v", preRes)
	}
	if uc, ok := storage.LoadUnitCache(storage.UnitCachePath(impactGitDir(t, pretestRepo))); ok && len(uc.FullEntries) > 0 {
		t.Fatalf("pretest repo must never write FullEntries: %+v", uc.FullEntries)
	}

	// 6. Zero-test full run blocks #104 and does not write FullEntries.
	t.Setenv("STUB_NODE_MODE", "zero-full")
	zeroRepo := initNodeImpactRepo(t, nodeVitestTOML, nodeVitestPkgJSON)
	zeroRes := Run(Options{ExplicitCwd: zeroRepo})
	if zeroRes.ExitCode == 0 || !strings.Contains(zeroRes.Reason, "zero test") {
		t.Fatalf("zero-test full run must block #104: %+v", zeroRes)
	}
	if uc, ok := storage.LoadUnitCache(storage.UnitCachePath(impactGitDir(t, zeroRepo))); ok && len(uc.FullEntries) > 0 {
		t.Fatalf("zero-test full run must not write FullEntries: %+v", uc.FullEntries)
	}
	t.Setenv("STUB_NODE_MODE", "")

	// 7. jest --runInBand via npm test must NOT enter impact/cache (would drop --runInBand).
	runInBandPkg := `{"name":"fixture","scripts":{"test":"jest --runInBand"},"devDependencies":{"jest":"^30.0.0"}}`
	runInBandTOML := strings.Replace(nodeVitestTOML, `["node", "node_modules/vitest/vitest.js", "run"]`, `["npm", "test", "--silent"]`, 1)
	ribRepo := initNodeImpactRepo(t, runInBandTOML, runInBandPkg)
	cfg, cfgErr := config.Load(ribRepo)
	if cfgErr != nil {
		t.Fatal(cfgErr)
	}
	if adapter, canonical, mismatch := resolveNodeImpactAdapter(ribRepo, cfg); adapter != "jest" || canonical || mismatch != "" {
		t.Fatalf("jest --runInBand adapter resolution = adapter=%q canonical=%v mismatch=%q", adapter, canonical, mismatch)
	}
	_ = Run(Options{ExplicitCwd: ribRepo})
	if uc, ok := storage.LoadUnitCache(storage.UnitCachePath(impactGitDir(t, ribRepo))); ok && len(uc.FullEntries) > 0 {
		t.Fatalf("jest --runInBand repo must never write FullEntries: %+v", uc.FullEntries)
	}

	// 8. Vitest custom root (root: "./web"): absolute opts.related resolves web/src/b.ts -> web/src/b.test.ts.
	t.Setenv("STUB_VITEST_ROOT", "web")
	webRepo := initNodeImpactRepo(t, nodeVitestTOML, nodeVitestPkgJSON)
	scopedWrite(t, webRepo, "web/src/b.ts", "export const wb = 1;\n")
	if cold := Run(Options{ExplicitCwd: webRepo}); cold.ExitCode != 0 {
		t.Fatalf("custom root cold run failed: %+v", cold)
	}
	scopedWrite(t, webRepo, "web/src/b.ts", "export const wb = 2;\n")
	imp := Run(Options{ExplicitCwd: webRepo})
	if imp.ExitCode != 0 || imp.Scope != "impact:1/4" {
		t.Fatalf("custom root Vitest impact failed (opts.related must be absolute): %+v", imp)
	}
}
