package run

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func clearImpactTestCIEnv(t *testing.T) {
	t.Helper()
	keys := []string{"CI", "GITHUB_ACTIONS", "GITLAB_CI", "BUILDKITE", "CIRCLECI", "TF_BUILD", "GOFLAGS"}
	for _, key := range keys {
		prev, had := os.LookupEnv(key)
		_ = os.Unsetenv(key)
		k, p, h := key, prev, had
		t.Cleanup(func() {
			if h {
				_ = os.Setenv(k, p)
			} else {
				_ = os.Unsetenv(k)
			}
		})
	}
}

func listRepoObjects(t *testing.T, gitDir string) string {
	t.Helper()
	objDir := filepath.Join(gitDir, "objects")
	var files []string
	err := filepath.WalkDir(objDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(objDir, path)
		if relErr != nil {
			return relErr
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s): %v", objDir, err)
	}
	sort.Strings(files)
	return strings.Join(files, "\n")
}

func initMultiModuleImpactRepo(t *testing.T) string {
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
	runGit("config", "user.name", "Impact Inspect Test")
	runGit("config", "user.email", "impact@example.invalid")
	runGit("config", "commit.gpgsign", "false")

	files := map[string]string{
		"go.mod":              "module example.com/root\n\ngo 1.24.0\n",
		"pkg/a/a.go":          "package a\nfunc Val() int { return 1 }\n",
		"pkg/a/a_test.go":     "package a\nimport \"testing\"\nfunc TestA(t *testing.T) { if Val() != 1 { t.Fatal() } }\n",
		"pkg/b/b.go":          "package b\nfunc Val() int { return 2 }\n",
		"pkg/b/b_test.go":     "package b\nimport \"testing\"\nfunc TestB(t *testing.T) { if Val() != 2 { t.Fatal() } }\n",
		"pkg/e2e/e2e_test.go": "package e2e\nimport (\n\t\"os/exec\"\n\t\"testing\"\n)\nfunc TestE2E(t *testing.T) { _ = exec.Command(\"true\") }\n",
		"shared/go.mod":       "module example.com/shared\n\ngo 1.24.0\n",
		"shared/s.go":         "package shared\nfunc Msg() string { return \"v1\" }\n",
		"shared/s_test.go":    "package shared\nimport \"testing\"\nfunc TestMsg(t *testing.T) { if Msg() == \"\" { t.Fatal() } }\n",
		"ui-app/go.mod":       "module example.com/ui\n\ngo 1.24.0\n\nreplace example.com/shared => ../shared\n\nrequire example.com/shared v0.0.0\n",
		"ui-app/view.go":      "package ui\nimport \"example.com/shared\"\nfunc Title() string { return shared.Msg() }\n",
		"ui-app/view_test.go": "package ui\nimport \"testing\"\nfunc TestTitle(t *testing.T) { if Title() == \"\" { t.Fatal() } }\n",
		"README.md":           "# demo\n",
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

func decodeImpactJSON(t *testing.T, res InspectResult) inspectImpactJSONPayload {
	t.Helper()
	if res.ExitCode != 0 {
		t.Fatalf("unexpected exit=%d reason=%q action=%q", res.ExitCode, res.Reason, res.Action)
	}
	var payload inspectImpactJSONPayload
	if err := json.Unmarshal([]byte(res.JSON), &payload); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, res.JSON)
	}
	return payload
}

func TestInspectImpactUnifiedLifecycleAndZeroWrites(t *testing.T) {
	clearImpactTestCIEnv(t)
	repo := initMultiModuleImpactRepo(t)
	gitDir := impactGitDir(t, repo)

	// 1. Before first run: baseline_source=none, modules include root + shared + ui-app.
	objsBefore := listRepoObjects(t, gitDir)
	cold := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if listRepoObjects(t, gitDir) != objsBefore {
		t.Fatal("cold inspect --impact --json wrote to .git/objects/")
	}
	if cold.SchemaVersion != 1 || !cold.ReadOnly || !cold.Advisory || cold.Adapter != "go" || cold.Mode != "auto" || cold.Decision != "fallback" || cold.BaselineSource != "none" {
		t.Fatalf("unexpected cold payload: %+v", cold)
	}
	if strings.Join(cold.Modules, ",") != ".,shared,ui-app" {
		t.Fatalf("unexpected modules: %v", cold.Modules)
	}

	// 2. First full run establishes baseline and full-suite LRU cache.
	if res := Run(Options{Context: context.Background(), ExplicitCwd: repo}); res.ExitCode != 0 {
		t.Fatalf("initial run failed: exit=%d reason=%q tail=%s", res.ExitCode, res.Reason, res.Tail)
	}

	objsBefore = listRepoObjects(t, gitDir)
	reuseFull := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if listRepoObjects(t, gitDir) != objsBefore {
		t.Fatal("reuse_full inspect --impact --json wrote to .git/objects/")
	}
	if reuseFull.Decision != "reuse_full" || reuseFull.BaselineSource != "impact_baseline" || reuseFull.CurrentTree != reuseFull.BaselineTree {
		t.Fatalf("unexpected reuse_full payload: %+v", reuseFull)
	}
	textReuse := InspectImpact(Options{ExplicitCwd: repo})
	if textReuse.ExitCode != 0 || !strings.Contains(strings.Join(textReuse.Lines, "\n"), "REUSE_FULL") {
		t.Fatalf("unexpected reuse_full text: %+v", textReuse)
	}

	// 3. Edit ui-app/view.go -> impact selects ui-app only (module-scoped Auto-Suspect skips root e2e), action=execute.
	if err := os.WriteFile(filepath.Join(repo, "ui-app", "view.go"), []byte("package ui\nimport \"example.com/shared\"\nfunc Title() string { return shared.Msg() + \"!\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	objsBefore = listRepoObjects(t, gitDir)
	impactExec := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if listRepoObjects(t, gitDir) != objsBefore {
		t.Fatal("impact execute inspect --impact --json wrote to .git/objects/")
	}
	if impactExec.Decision != "impact" || impactExec.SelectedCount != 1 || impactExec.RunCount != 1 || impactExec.ReuseCount != 0 {
		t.Fatalf("unexpected impact execute payload: %+v", impactExec)
	}
	if impactExec.Units[0].ID != "example.com/ui" || impactExec.Units[0].ModuleDir != "ui-app" || impactExec.Units[0].Action != "execute" {
		t.Fatalf("unexpected impact unit: %+v", impactExec.Units[0])
	}
	textImpact := InspectImpact(Options{ExplicitCwd: repo})
	if textImpact.ExitCode != 0 || !strings.Contains(strings.Join(textImpact.Lines, "\n"), "IMPACT 1/") || !strings.Contains(strings.Join(textImpact.Lines, "\n"), "action=execute") {
		t.Fatalf("unexpected impact text: %+v", textImpact)
	}

	// 4. Execute impact run -> subsequent preview predicts action=reuse.
	if res := Run(Options{Context: context.Background(), ExplicitCwd: repo}); res.ExitCode != 0 {
		t.Fatalf("impact run failed: exit=%d reason=%q tail=%s", res.ExitCode, res.Reason, res.Tail)
	}
	objsBefore = listRepoObjects(t, gitDir)
	impactReuse := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if listRepoObjects(t, gitDir) != objsBefore {
		t.Fatal("impact reuse inspect --impact --json wrote to .git/objects/")
	}
	if impactReuse.Decision != "impact" || impactReuse.SelectedCount != 1 || impactReuse.RunCount != 0 || impactReuse.ReuseCount != 1 || impactReuse.Units[0].Action != "reuse" {
		t.Fatalf("unexpected impact reuse payload: %+v", impactReuse)
	}

	// 5. Env fingerprint drift -> fallback.
	t.Setenv("SYNTHETIC_INSPECT_DRIFT_VAR", "changed")
	drift := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if drift.Decision != "fallback" || !strings.Contains(strings.ToLower(drift.FallbackReason), "fingerprint") && !strings.Contains(strings.ToLower(drift.FallbackReason), "env") {
		t.Fatalf("expected fingerprint/env fallback, got %+v", drift)
	}
	_ = os.Unsetenv("SYNTHETIC_INSPECT_DRIFT_VAR")

	// 6. Non-Go file change -> fallback.
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nonGo := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if nonGo.Decision != "fallback" || len(nonGo.Units) != 0 {
		t.Fatalf("expected non-Go fallback, got %+v", nonGo)
	}

	// 7. mode = "off" -> fallback.
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests.impact]\nmode = \"off\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	disabled := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if disabled.Mode != "off" || disabled.Decision != "fallback" || !strings.Contains(disabled.FallbackReason, "disabled") {
		t.Fatalf("expected mode=off fallback, got %+v", disabled)
	}

	// 8. Corrupt baseline is preserved untouched and returns fallback.
	if err := os.Remove(filepath.Join(repo, ".dfs.toml")); err != nil {
		t.Fatal(err)
	}
	basePath := storage.ImpactBaselinePath(gitDir)
	corruptBody := "{corrupt-baseline"
	if err := os.WriteFile(basePath, []byte(corruptBody), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if corrupt.Decision != "fallback" || !strings.Contains(corrupt.FallbackReason, "unreadable") {
		t.Fatalf("expected corrupt baseline fallback, got %+v", corrupt)
	}
	if after, err := os.ReadFile(basePath); err != nil || string(after) != corruptBody {
		t.Fatalf("inspect --impact mutated corrupt baseline: err=%v body=%q", err, after)
	}
}

func TestInspectImpactNonGoAndBrokenConfig(t *testing.T) {
	clearImpactTestCIEnv(t)

	initPlain := func(files map[string]string) string {
		t.Helper()
		repo := t.TempDir()
		cmd := exec.Command("git", "-C", repo, "init", "-q")
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
		for rel, body := range files {
			p := filepath.Join(repo, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return repo
	}

	pyRepo := initPlain(map[string]string{"pyproject.toml": "[tool.pytest.ini_options]\n", "test_a.py": "def test_a(): pass\n"})
	py := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: pyRepo}))
	if py.Adapter != "pytest" || py.Decision != "fallback" {
		t.Fatalf("unexpected pytest payload: %+v", py)
	}

	nodeRepo := initPlain(map[string]string{
		"package.json": `{"devDependencies":{"vitest":"^3.0.0"},"scripts":{"test":"vitest run"}}`,
	})
	node := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: nodeRepo}))
	if node.Adapter != "vitest" || node.Decision != "fallback" {
		t.Fatalf("unexpected vitest payload: %+v", node)
	}

	brokenRepo := initPlain(map[string]string{
		".dfs.toml": "[tests]\nsynthetic_private_key = true\n",
	})
	res := InspectImpactJSON(Options{ExplicitCwd: brokenRepo})
	if res.ExitCode != 1 || res.JSON != "" || strings.Contains(res.Reason, "synthetic_private_key") {
		t.Fatalf("broken config must fail closed without leaking raw text: %+v", res)
	}
}

func TestInspectImpactSanitizationAndTruncation(t *testing.T) {
	winAbs := "C:" + `\` + "Users" + `\` + "alice" + `\` + "secret"
	if got := sanitizeImpactText(winAbs); got != "<absolute-path>" {
		t.Fatalf("windows abs path not redacted: %q", got)
	}
	posixAbs := "/" + "home" + "/" + "alice" + "/" + "secret"
	if got := sanitizeImpactText(posixAbs); got != "<absolute-path>" {
		t.Fatalf("posix abs path not redacted: %q", got)
	}
	if got := sanitizeImpactText("line1\nline2\t"); got != "line1 line2 " {
		t.Fatalf("control chars not sanitized: %q", got)
	}

	units := make([]inspectImpactUnitJSON, 0, maxInspectImpactJSONUnits+15)
	for i := 0; i < maxInspectImpactJSONUnits+15; i++ {
		units = append(units, inspectImpactUnitJSON{
			ID:        fmt.Sprintf("example.com/pkg/%d", i),
			ModuleDir: ".",
			Action:    "execute",
			Cacheable: true,
			Reason:    "code change",
		})
	}
	payload := inspectImpactJSONPayload{
		SchemaVersion:   InspectJSONSchemaVersion,
		ReadOnly:        true,
		Advisory:        true,
		Modules:         []string{"."},
		MatchedTriggers: []string{},
		Units:           units,
	}
	if len(payload.Units) > maxInspectImpactJSONUnits {
		payload.Units = payload.Units[:maxInspectImpactJSONUnits]
		payload.UnitsTruncated = true
	}
	encoded, err := encodeInspectJSON(payload)
	if err != nil {
		t.Fatal(err)
	}
	var decoded inspectImpactJSONPayload
	if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.UnitsTruncated || len(decoded.Units) != maxInspectImpactJSONUnits || decoded.MatchedTriggers == nil {
		t.Fatalf("unexpected truncated payload: truncated=%v len=%d triggers=%v", decoded.UnitsTruncated, len(decoded.Units), decoded.MatchedTriggers)
	}
}
