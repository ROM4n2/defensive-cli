package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const e2eStubVitestNodeESM = `
import path from "node:path";

export async function createVitest(mode, opts) {
  if (mode !== "test") throw new Error("expected mode 'test'");
  if (!opts || opts.watch !== false || opts.run !== true) {
    throw new Error("expected watch:false, run:true");
  }
  if (Object.prototype.hasOwnProperty.call(opts, "changed")) {
    throw new Error("must not use opts.changed");
  }
  if (process.env.VITEST !== "true" || process.env.TEST !== "true") {
    throw new Error("expected VITEST=true and TEST=true");
  }
  const cwd = process.cwd();
  const all = ["src/a.test.ts", "src/b.test.ts", "src/c.test.ts", "src/d.test.ts"];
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
        const norm = path.relative(cwd, c).replace(/\\/g, "/");
        if (norm === "src/a.ts") out.push({ moduleId: path.join(cwd, "src/a.test.ts") });
        if (norm === "src/b.ts") out.push({ moduleId: path.join(cwd, "src/b.test.ts") });
      }
      return out;
    },
    async close() {},
  };
}
`

const e2eStubVitestJS = `
const fs = require("fs");
const args = process.argv.slice(2);
const allTests = ["src/a.test.ts", "src/b.test.ts", "src/c.test.ts", "src/d.test.ts"];

function opt(name) {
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
  const mode = process.env.E2E_NODE_MODE || "";
  if (process.env.NODE_ENV === "e2e-fail") {
    console.error("NODE_ENV e2e failure");
    process.exit(1);
  }
  const outFile = opt("--outputFile");
  const files = args.slice(1).filter(a => !a.startsWith("-") && a.endsWith(".ts"));
  const runFiles = files.length > 0 ? files : allTests;
  if (mode === "missing-report") {
    console.log("Tests 1 passed (1)");
    process.exit(0);
  }
  if (mode === "zero-tests") {
    if (outFile) {
      fs.writeFileSync(outFile, JSON.stringify({
        success: true, numPassedTests: 0, numFailedTests: 0,
        testResults: runFiles.map(f => ({ name: f, status: "passed", assertionResults: [] })),
      }));
    }
    console.log("Tests 0 passed (0)");
    process.exit(0);
  }
  if (mode === "fail") {
    if (outFile) {
      fs.writeFileSync(outFile, JSON.stringify({
        success: false, numPassedTests: 0, numFailedTests: 1, numFailedTestSuites: 1,
        testResults: runFiles.map(f => ({ name: f, status: "failed", assertionResults: [{ status: "failed" }] })),
      }));
    }
    console.error("FAIL");
    process.exit(1);
  }
  if (outFile) {
    fs.writeFileSync(outFile, JSON.stringify({
      success: true, numPassedTests: runFiles.length, numFailedTests: 0, numFailedTestSuites: 0,
      testResults: runFiles.map(f => ({ name: f, status: "passed", assertionResults: [{ status: "passed" }] })),
    }));
  }
  console.log("Tests " + runFiles.length + " passed (" + runFiles.length + ")");
  process.exit(0);
}
process.exit(2);
`

const e2eStubJestJS = `
const fs = require("fs");
const path = require("path");
const args = process.argv.slice(2);
const root = process.cwd();
const allTests = ["src/a.test.js", "src/b.test.js", "src/c.test.js", "src/d.test.js"];

function opt(name) {
  const prefix = name + "=";
  for (let i = 0; i < args.length; i++) {
    if (args[i].startsWith(prefix)) return args[i].slice(prefix.length);
    if (args[i] === name && i + 1 < args.length) return args[i + 1];
  }
  return "";
}

if (args.includes("--listTests")) {
  const idx = args.indexOf("--findRelatedTests");
  if (idx === -1) {
    console.log(JSON.stringify(allTests.map(f => path.join(root, f))));
    process.exit(0);
  }
  const changed = args.slice(idx + 1).map(p => p.replace(/\\/g, "/"));
  const out = [];
  if (changed.includes("src/a.js")) out.push(path.join(root, "src/a.test.js"));
  if (changed.includes("src/b.js")) out.push(path.join(root, "src/b.test.js"));
  console.log(JSON.stringify(out));
  process.exit(0);
}

const outFile = opt("--outputFile");
const files = args.filter(a => !a.startsWith("-") && a.endsWith(".js"));
const runFiles = files.length > 0 ? files : allTests;
if (outFile) {
  // Emit real Jest --json format (name + assertionResults).
  fs.writeFileSync(outFile, JSON.stringify({
    success: true, numPassedTests: runFiles.length, numFailedTests: 0, numFailedTestSuites: 0,
    testResults: runFiles.map(f => ({
      name: path.join(root, f),
      status: "passed",
      assertionResults: [{ status: "passed" }],
    })),
  }));
}
console.log("Tests: " + runFiles.length + " passed, " + runFiles.length + " total");
process.exit(0);
`

func seedNodeE2ERepo(t *testing.T, adapter string) string {
	t.Helper()
	repo := initRepo(t, filepath.Join(t.TempDir(), "repo"))
	ext := "ts"
	stub := e2eStubVitestJS
	script := "vitest run"
	cmdLine := `["node", "node_modules/vitest/vitest.js", "run"]`
	pkgManifest := `{"name":"vitest","version":"3.2.4","bin":{"vitest":"./vitest.js"},"exports":{"./node":{"types":"./dist/node.d.ts","default":"./dist/node.js"}}}`
	if adapter == "jest" {
		ext = "js"
		stub = e2eStubJestJS
		script = "jest --ci"
		cmdLine = `["node", "node_modules/jest/jest.js", "--ci"]`
		pkgManifest = `{"name":"jest","version":"1.0.0","bin":{"jest":"./jest.js"}}`
	}
	tomlBody := "[tests]\ncommand = " + cmdLine + "\n\n" +
		"[tests.impact]\nenabled = true\nmax_affected_ratio = 0.6\n\n" +
		"[[tests.impact.triggers]]\nname = \"contract-edge\"\npaths = [\"src/a." + ext + "\"]\ntargets = [\"src/c.test." + ext + "\"]\n\n" +
		"[tests.cache]\nenv_keys = []\nmax_full_entries = 4\n"

	files := map[string]string{
		".gitignore":                                      "node_modules/\n",
		".dfs.toml":                                       tomlBody,
		"package.json":                                    `{"name":"node-e2e","scripts":{"test":"` + script + `"},"devDependencies":{"` + adapter + `":"^1.0.0"}}`,
		"src/a." + ext:                                    "export const a = 1;\n",
		"src/a.test." + ext:                               "// test a\n",
		"src/b." + ext:                                    "export const b = 2;\n",
		"src/b.test." + ext:                               "// test b\n",
		"src/c." + ext:                                    "export const c = 3;\n",
		"src/c.test." + ext:                               "// test c\n",
		"src/d." + ext:                                    "export const d = 4;\n",
		"src/d.test." + ext:                               "// test d\n",
		"node_modules/" + adapter + "/package.json":       pkgManifest,
		"node_modules/" + adapter + "/" + adapter + ".js": stub,
	}
	if adapter == "vitest" {
		files["node_modules/vitest/dist/node.js"] = e2eStubVitestNodeESM
	}
	for rel, body := range files {
		writeFile(t, filepath.Join(repo, filepath.FromSlash(rel)), body)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed node e2e repo")
	return repo
}

func TestImpactNodeE2EVitestAndJestLifecycle(t *testing.T) {
	t.Run("vitest", func(t *testing.T) {
		repo := seedNodeE2ERepo(t, "vitest")
		gitDir := strings.TrimSpace(runGit(t, repo, "rev-parse", "--absolute-git-dir").Stdout)

		// 1. Cold full run saves baseline via vitest/node createVitest.
		cold := runCLI(t, repo, 0, []string{"run"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "test"}))
		if !strings.Contains(cold.Stdout, "[NOTE] impact fallback to full suite:") || !strings.Contains(cold.Stdout, "verified: all @ tree ") {
			t.Fatalf("unexpected cold vitest output:\n%s", cold.Stdout)
		}

		// 2. Edit src/a.ts -> selects src/a.test.ts + trigger src/c.test.ts (2/4), source=executed.
		writeFile(t, filepath.Join(repo, "src/a.ts"), "export const a = 2;\n")
		imp := runCLI(t, repo, 0, []string{"run"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "test"}))
		if !strings.Contains(imp.Stdout, "verified: impact:2/4 @ tree ") || !strings.Contains(imp.Stdout, "source=executed") {
			t.Fatalf("unexpected vitest impact output:\n%s", imp.Stdout)
		}

		// Stop accepts impact receipt.
		runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, withUnset(unsetCIEnv()...))

		// Receipt text & markdown checks.
		textRec := runCLI(t, repo, 0, []string{"receipt"}, withUnset(unsetCIEnv()...))
		for _, want := range []string{"impact (impact:2/4)", "baseline tree:", "source: executed", "impact summary: ran=2 reused=0 total=4", "impact triggers: contract-edge"} {
			if !strings.Contains(textRec.Stdout, want) {
				t.Errorf("receipt text missing %q:\n%s", want, textRec.Stdout)
			}
		}
		mdRec := runCLI(t, repo, 0, []string{"receipt", "--format", "markdown"}, withUnset(unsetCIEnv()...))
		for _, want := range []string{"impact (impact:2/4)", "baseline tree", "ran=2 reused=0 total=4", "names omitted"} {
			if !strings.Contains(mdRec.Stdout, want) {
				t.Errorf("receipt markdown missing %q:\n%s", want, mdRec.Stdout)
			}
		}

		// 3. #104 zero-test and missing report block on impact runs.
		zeroRes := runCLI(t, repo, 1, []string{"run"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "test", "E2E_NODE_MODE": "zero-tests"}))
		if !strings.Contains(zeroRes.Stderr, "zero test") {
			t.Fatalf("expected #104 zero test block:\n%s", zeroRes.Stderr)
		}
		// Re-establish baseline after failure (#113/#117) before exercising missing-report on impact run.
		runCLI(t, repo, 0, []string{"run"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "test"}))
		writeFile(t, filepath.Join(repo, "src/b.ts"), "export const b = 20;\n")
		missRes := runCLI(t, repo, 1, []string{"run"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "test", "E2E_NODE_MODE": "missing-report"}))
		if !strings.Contains(missRes.Stderr, "zero test") {
			t.Fatalf("expected #104 missing report block:\n%s", missRes.Stderr)
		}

		// 4. --fresh and CI=true bypass impact selection.
		fresh := runCLI(t, repo, 0, []string{"run", "--fresh"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "test"}))
		if !strings.Contains(fresh.Stdout, "verified: all @ tree ") || !strings.Contains(fresh.Stdout, "fresh run") {
			t.Fatalf("unexpected --fresh output:\n%s", fresh.Stdout)
		}
		ciRun := runCLI(t, repo, 0, []string{"run"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "test", "CI": "true"}))
		if !strings.Contains(ciRun.Stdout, "verified: all @ tree ") || !strings.Contains(ciRun.Stdout, "CI environment") {
			t.Fatalf("unexpected CI output:\n%s", ciRun.Stdout)
		}

		// 5. #103 failed rerun revokes receipt and Stop blocks.
		runCLI(t, repo, 1, []string{"run"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "e2e-fail"}))
		runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, withUnset(unsetCIEnv()...))

		// 6. Corrupt baseline & unit cache fail closed to full all.
		if err := os.WriteFile(filepath.Join(gitDir, "dfs-impact-baseline.json"), []byte("{corrupt"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitDir, "dfs-unit-cache.json"), []byte("{corrupt"), 0o644); err != nil {
			t.Fatal(err)
		}
		rec := runCLI(t, repo, 0, []string{"run"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "test"}))
		if !strings.Contains(rec.Stdout, "[NOTE] impact fallback to full suite:") || !strings.Contains(rec.Stdout, "verified: all @ tree ") {
			t.Fatalf("corrupt cache must fail closed:\n%s", rec.Stdout)
		}
	})

	t.Run("jest", func(t *testing.T) {
		repo := seedNodeE2ERepo(t, "jest")

		cold := runCLI(t, repo, 0, []string{"run"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "test"}))
		if !strings.Contains(cold.Stdout, "[NOTE] impact fallback to full suite:") || !strings.Contains(cold.Stdout, "verified: all @ tree ") {
			t.Fatalf("unexpected cold jest output:\n%s", cold.Stdout)
		}

		writeFile(t, filepath.Join(repo, "src/a.js"), "export const a = 42;\n")
		imp := runCLI(t, repo, 0, []string{"run"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "test"}))
		if !strings.Contains(imp.Stdout, "verified: impact:2/4 @ tree ") || !strings.Contains(imp.Stdout, "source=executed") {
			t.Fatalf("unexpected jest impact output:\n%s", imp.Stdout)
		}
		runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, withUnset(unsetCIEnv()...))
	})
}
