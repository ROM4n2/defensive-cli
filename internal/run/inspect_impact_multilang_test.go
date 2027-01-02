package run

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func snapshotGitDirState(t *testing.T, gitDir string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(gitDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(gitDir, p)
		if relErr != nil || rel == "." {
			return relErr
		}
		slash := filepath.ToSlash(rel)
		if d.IsDir() {
			lines = append(lines, slash+"|dir")
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil {
			return statErr
		}
		// Skip mtime/content-free git freshen_file utime() on existing loose
		// objects, while still catching any added/removed/resized file anywhere
		// under .git/ and any byte change in index, refs, or dfs-* state files.
		if strings.HasPrefix(slash, "objects/") {
			lines = append(lines, fmt.Sprintf("%s|file|%d", slash, info.Size()))
			return nil
		}
		body, readErr := os.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		sum := sha256.Sum256(body)
		lines = append(lines, fmt.Sprintf("%s|file|%d|%s", slash, info.Size(), hex.EncodeToString(sum[:8])))
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s): %v", gitDir, err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func TestInspectImpactPythonLifecycleZeroGitWritesAndEnvDrift(t *testing.T) {
	clearImpactTestCIEnv(t)
	root, stub, _ := initPythonImpactStubRepo(t, nil)
	gd := impactGitDir(t, root)
	tomlBody := fmt.Sprintf(`[tests]
command = [%q, "-q"]

[tests.impact]
enabled = true
adapter = "pytest"
max_affected_ratio = 0.6

[tests.cache]
max_full_entries = 8
`, filepath.ToSlash(stub))
	scopedWrite(t, root, ".dfs.toml", tomlBody)
	runGitCmd(t, root, "add", ".dfs.toml")
	runGitCmd(t, root, "commit", "-qm", "add dfs config")

	// 1. Cold state (no baseline).
	before := snapshotGitDirState(t, gd)
	cold := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: root}))
	if after := snapshotGitDirState(t, gd); after != before {
		t.Fatalf("cold python inspect wrote to .git/:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if cold.SchemaVersion != 1 || !cold.ReadOnly || !cold.Advisory || cold.Adapter != "pytest" || cold.Decision != "fallback" || cold.BaselineSource != "none" {
		t.Fatalf("unexpected cold python payload: %+v", cold)
	}

	// 2. Establish baseline via full run -> inspect reports reuse_full with zero .git writes.
	if res := Run(Options{ExplicitCwd: root}); res.ExitCode != 0 {
		t.Fatalf("python full run failed: %+v", res)
	}
	before = snapshotGitDirState(t, gd)
	reuseFull := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: root}))
	if after := snapshotGitDirState(t, gd); after != before {
		t.Fatalf("reuse_full python inspect wrote to .git/:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if reuseFull.Decision != "reuse_full" || reuseFull.Adapter != "pytest" || reuseFull.BaselineSource != "impact_baseline" {
		t.Fatalf("unexpected python reuse_full payload: %+v", reuseFull)
	}
	textReuse := InspectImpact(Options{ExplicitCwd: root})
	if textReuse.ExitCode != 0 || !strings.Contains(strings.Join(textReuse.Lines, "\n"), "Python (pytest) impact plan: REUSE_FULL") {
		t.Fatalf("unexpected python reuse_full text: %+v", textReuse)
	}

	// 3. Edit src/app/math.py -> inspect selects tests/sub/test_math.py with action=execute.
	scopedWrite(t, root, "src/app/math.py", "def add(a, b):\n    return a + b + 0\n")
	before = snapshotGitDirState(t, gd)
	impExec := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: root}))
	if after := snapshotGitDirState(t, gd); after != before {
		t.Fatalf("impact execute python inspect wrote to .git/:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if impExec.Decision != "impact" || impExec.SelectedCount != 1 || impExec.RunCount != 1 || impExec.ReuseCount != 0 {
		t.Fatalf("unexpected python impact execute payload: %+v", impExec)
	}
	if impExec.Units[0].ID != "tests/sub/test_math.py" || impExec.Units[0].Action != "execute" || !impExec.Units[0].Cacheable || impExec.Units[0].ModuleDir != "." {
		t.Fatalf("unexpected python impact unit: %+v", impExec.Units[0])
	}

	// 4. Run bare `dfs-cli run` (saves UnitProof) -> inspect predicts action=reuse.
	if res := Run(Options{ExplicitCwd: root}); res.ExitCode != 0 {
		t.Fatalf("python impact run failed: %+v", res)
	}
	before = snapshotGitDirState(t, gd)
	impReuse := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: root}))
	if after := snapshotGitDirState(t, gd); after != before {
		t.Fatalf("impact reuse python inspect wrote to .git/:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if impReuse.Decision != "impact" || impReuse.RunCount != 0 || impReuse.ReuseCount != 1 || impReuse.Units[0].Action != "reuse" {
		t.Fatalf("unexpected python impact reuse payload: %+v", impReuse)
	}

	// 5. Env drift populates changed_env_keys and removed_env_keys_count without leaking values.
	const envKey = "DFS_PY_INSPECT_ENV_KEY"
	t.Setenv(envKey, "secret-value-py")
	if err := storage.DiscardUnitCache(storage.UnitCachePath(gd)); err != nil {
		t.Fatal(err)
	}
	resJSON := InspectImpactJSON(Options{ExplicitCwd: root})
	drift := decodeImpactJSON(t, resJSON)
	if drift.Decision != "fallback" || len(drift.ChangedEnvKeys) != 1 || drift.ChangedEnvKeys[0] != envKey {
		t.Fatalf("expected changed_env_keys=[%s], got %+v", envKey, drift)
	}
	if strings.Contains(resJSON.JSON, "secret-value-py") {
		t.Fatalf("inspect JSON leaked env value: %s", resJSON.JSON)
	}

	// 6. mode = "off" and corrupt baseline stay read-only and return fallback.
	scopedWrite(t, root, ".dfs.toml", "[tests.impact]\nadapter = \"pytest\"\nmode = \"off\"\n")
	off := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: root}))
	if off.Mode != "off" || off.Decision != "fallback" || !strings.Contains(off.FallbackReason, "disabled") {
		t.Fatalf("unexpected mode=off payload: %+v", off)
	}
	scopedWrite(t, root, ".dfs.toml", tomlBody)
	basePath := storage.ImpactBaselinePath(gd)
	if err := os.WriteFile(basePath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: root}))
	if corrupt.Decision != "fallback" || !strings.Contains(corrupt.FallbackReason, "unreadable") {
		t.Fatalf("unexpected corrupt baseline payload: %+v", corrupt)
	}
	if raw, _ := os.ReadFile(basePath); string(raw) != "{corrupt" {
		t.Fatalf("inspect mutated corrupt baseline: %q", string(raw))
	}
}

func TestInspectImpactNodeVitestZeroGitWritesAndEnvDrift(t *testing.T) {
	clearImpactTestCIEnv(t)
	t.Setenv("STUB_NODE_MODE", "")
	t.Setenv("NODE_ENV", "test")
	repo := initNodeImpactRepo(t, nodeVitestTOML, nodeVitestPkgJSON)
	gd := impactGitDir(t, repo)

	if cold := Run(Options{ExplicitCwd: repo}); cold.ExitCode != 0 {
		t.Fatalf("vitest cold run failed: %+v", cold)
	}

	// 1. reuse_full with zero .git writes.
	before := snapshotGitDirState(t, gd)
	reuseFull := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if after := snapshotGitDirState(t, gd); after != before {
		t.Fatalf("reuse_full vitest inspect wrote to .git/:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if reuseFull.Decision != "reuse_full" || reuseFull.Adapter != "vitest" {
		t.Fatalf("unexpected vitest reuse_full payload: %+v", reuseFull)
	}

	// 2. Edit src/a.ts -> Vitest list probe uses isolated OS temp dir, zero .git writes, cacheable=false.
	scopedWrite(t, repo, "src/a.ts", "export const a = 42;\n")
	before = snapshotGitDirState(t, gd)
	imp := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if after := snapshotGitDirState(t, gd); after != before {
		t.Fatalf("impact vitest inspect wrote to .git/:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if imp.Decision != "impact" || imp.SelectedCount != 1 || imp.RunCount != 1 || imp.ReuseCount != 0 {
		t.Fatalf("unexpected vitest impact payload: %+v", imp)
	}
	if imp.Units[0].ID != "src/a.test.ts" || imp.Units[0].Action != "execute" || imp.Units[0].Cacheable {
		t.Fatalf("expected non-cacheable execute unit for vitest, got %+v", imp.Units[0])
	}
	textImp := InspectImpact(Options{ExplicitCwd: repo})
	if textImp.ExitCode != 0 || !strings.Contains(strings.Join(textImp.Lines, "\n"), "Node (vitest) impact plan: IMPACT 1/4") {
		t.Fatalf("unexpected vitest text output: %+v", textImp)
	}

	// 3. NODE_ENV drift populates changed_env_keys.
	t.Setenv("NODE_ENV", "production")
	if err := storage.DiscardUnitCache(storage.UnitCachePath(gd)); err != nil {
		t.Fatal(err)
	}
	drift := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if drift.Decision != "fallback" || len(drift.ChangedEnvKeys) != 1 || drift.ChangedEnvKeys[0] != "NODE_ENV" {
		t.Fatalf("expected changed_env_keys=[NODE_ENV], got %+v", drift)
	}
	t.Setenv("NODE_ENV", "test")

	// 4. Delete forces fallback.
	if err := os.Remove(filepath.Join(repo, "src/a.ts")); err != nil {
		t.Fatal(err)
	}
	del := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if del.Decision != "fallback" || !strings.Contains(del.FallbackReason, "deleted") {
		t.Fatalf("expected deleted file fallback, got %+v", del)
	}
}
