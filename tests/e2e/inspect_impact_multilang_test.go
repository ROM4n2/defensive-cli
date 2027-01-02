package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type inspectImpactE2EPayload struct {
	SchemaVersion       int      `json:"schema_version"`
	ReadOnly            bool     `json:"read_only"`
	Advisory            bool     `json:"advisory"`
	Adapter             string   `json:"adapter"`
	Mode                string   `json:"mode"`
	Decision            string   `json:"decision"`
	BaselineSource      string   `json:"baseline_source"`
	SelectedCount       int      `json:"selected_count"`
	RunCount            int      `json:"run_count"`
	ReuseCount          int      `json:"reuse_count"`
	FallbackReason      string   `json:"fallback_reason"`
	ChangedEnvKeys      []string `json:"changed_env_keys"`
	RemovedEnvKeysCount int      `json:"removed_env_keys_count"`
	Units               []struct {
		ID        string `json:"id"`
		Action    string `json:"action"`
		Cacheable bool   `json:"cacheable"`
	} `json:"units"`
}

func snapshotE2EGitDir(t *testing.T, gitDir string) string {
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
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func decodeInspectImpactE2E(t *testing.T, raw string) inspectImpactE2EPayload {
	t.Helper()
	var p inspectImpactE2EPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatalf("invalid inspect --impact JSON: %v\n%s", err, raw)
	}
	return p
}

func TestInspectImpactMultilangReadOnlyE2E(t *testing.T) {
	e2eParallel(t)
	t.Run("python", func(t *testing.T) {
		repo, _ := seedPythonE2ERepo(t)
		gitDir := strings.TrimSpace(runGit(t, repo, "rev-parse", "--absolute-git-dir").Stdout)
		runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))

		writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b + 0\n")
		before := snapshotE2EGitDir(t, gitDir)
		out := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"}, withUnset(unsetCIEnv()...))
		if after := snapshotE2EGitDir(t, gitDir); after != before {
			t.Fatalf("python inspect --impact modified .git/:\nbefore:\n%s\nafter:\n%s", before, after)
		}
		p := decodeInspectImpactE2E(t, out.Stdout)
		if p.SchemaVersion != 1 || !p.ReadOnly || !p.Advisory || p.Adapter != "pytest" || p.Decision != "impact" || p.RunCount != 1 {
			t.Fatalf("unexpected python inspect payload: %+v", p)
		}
		if len(p.Units) != 1 || p.Units[0].ID != "tests/sub/test_math.py" || !p.Units[0].Cacheable {
			t.Fatalf("unexpected python inspect units: %+v", p.Units)
		}

		// Env drift reports changed_env_keys without leaking value.
		driftOut := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"DFS_E2E_PY_DRIFT": "super-secret-value"}))
		drift := decodeInspectImpactE2E(t, driftOut.Stdout)
		if drift.Decision != "fallback" || len(drift.ChangedEnvKeys) != 1 || drift.ChangedEnvKeys[0] != "DFS_E2E_PY_DRIFT" {
			t.Fatalf("unexpected python env drift payload: %+v", drift)
		}
		if strings.Contains(driftOut.Stdout, "super-secret-value") {
			t.Fatalf("inspect leaked env value:\n%s", driftOut.Stdout)
		}
	})

	t.Run("node_vitest", func(t *testing.T) {
		repo := seedNodeE2ERepo(t, "vitest")
		gitDir := strings.TrimSpace(runGit(t, repo, "rev-parse", "--absolute-git-dir").Stdout)
		env := []cliOption{withUnset(unsetCIEnv()...), withEnv(map[string]string{"NODE_ENV": "test"})}
		runCLI(t, repo, 0, []string{"run"}, env...)

		writeFile(t, filepath.Join(repo, "src/a.ts"), "export const a = 7;\n")
		before := snapshotE2EGitDir(t, gitDir)
		out := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"}, env...)
		if after := snapshotE2EGitDir(t, gitDir); after != before {
			t.Fatalf("vitest inspect --impact modified .git/:\nbefore:\n%s\nafter:\n%s", before, after)
		}
		p := decodeInspectImpactE2E(t, out.Stdout)
		if p.SchemaVersion != 1 || !p.ReadOnly || !p.Advisory || p.Adapter != "vitest" || p.Decision != "impact" || p.RunCount != 2 || p.ReuseCount != 0 {
			t.Fatalf("unexpected vitest inspect payload: %+v", p)
		}
		for _, u := range p.Units {
			if u.Action != "execute" || u.Cacheable {
				t.Fatalf("vitest unit must be execute & non-cacheable: %+v", u)
			}
		}

		// Env drift reports changed_env_keys.
		driftOut := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"},
			withUnset(unsetCIEnv()...),
			withEnv(map[string]string{"NODE_ENV": "production"}))
		drift := decodeInspectImpactE2E(t, driftOut.Stdout)
		if drift.Decision != "fallback" || len(drift.ChangedEnvKeys) != 1 || drift.ChangedEnvKeys[0] != "NODE_ENV" {
			t.Fatalf("unexpected vitest env drift payload: %+v", drift)
		}
	})
}
