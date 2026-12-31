package check

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGateHygienePreCommitCIAndBaseline(t *testing.T) {
	repo := initCheckRepo(t, "")
	writeRepoFile(t, repo, "go.mod", "module example.com/ghygiene\n")
	writeRepoFile(t, repo, ".dfs.toml", `
[gate.hygiene]
forbid_filenames = ["*_wave_*", "re:^tmp_"]

[gate.hygiene.max_lines_by_glob]
"ui/**/*.go" = 20
`)
	writeRepoFile(t, repo, "data/repo_hygiene.json", `{"max_source_lines_patterns":{"ui/special.go":30,"cmd/*.go":15}}`)
	writeRepoFile(t, repo, "ui/sub/view.go", strings.Repeat("// line\n", 21))
	writeRepoFile(t, repo, "ui/special.go", strings.Repeat("// line\n", 25))
	writeRepoFile(t, repo, "cmd/app.go", strings.Repeat("// line\n", 16))
	writeRepoFile(t, repo, "internal/helper_wave_1.go", "package internal\n")
	writeRepoFile(t, repo, "internal/tmp_debug.txt", "scratch\n")
	w1CheckGit(t, repo, "add", ".")

	for _, res := range []Result{
		PreCommit(Options{ExplicitCwd: repo, Only: "hygiene"}),
		CI(Options{ExplicitCwd: repo, Only: "hygiene"}),
	} {
		if res.ExitCode != 1 {
			t.Fatalf("expected hygiene block, got %+v", res)
		}
		var findings []string
		for _, ev := range res.Events {
			if ev.Kind == EventFinding {
				findings = append(findings, ev.Text)
			}
		}
		joined := strings.Join(findings, "\n")
		for _, want := range []string{
			"[BLOAT] ui/sub/view.go",
			"[BLOAT] cmd/app.go",
			"[FORBID_NAME] internal/helper_wave_1.go",
			"[FORBID_NAME] internal/tmp_debug.txt",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected finding %q in:\n%s", want, joined)
			}
		}
		if strings.Contains(joined, "ui/special.go") {
			t.Errorf("exact literal repo_hygiene.json cap (30) should override ui/**/*.go (20), got:\n%s", joined)
		}
	}

	// EmitBaseline buckets BLOAT from max_lines_by_glob, never FORBID_NAME.
	baseRes := EmitBaseline(Options{ExplicitCwd: repo, Only: "hygiene"})
	if baseRes.ExitCode != 0 {
		t.Fatalf("emit baseline failed: %+v", baseRes)
	}
	raw, err := os.ReadFile(filepath.Join(repo, "data", "repo_hygiene.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Ratchet map[string]int `json:"ratchet"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Ratchet["BLOAT|ui"] != 1 || parsed.Ratchet["BLOAT|cmd"] != 1 {
		t.Fatalf("expected BLOAT buckets for ui and cmd, got %v", parsed.Ratchet)
	}
	for key := range parsed.Ratchet {
		if strings.HasPrefix(key, "FORBID_NAME") {
			t.Fatalf("FORBID_NAME must never be written into ratchet baseline: %v", parsed.Ratchet)
		}
	}
}

func TestGateHygieneInvalidConfigFailsClosed(t *testing.T) {
	repo := initCheckRepo(t, "")
	writeRepoFile(t, repo, "go.mod", "module example.com/ghygiene\n")
	writeRepoFile(t, repo, ".dfs.toml", `
[gate.hygiene]
forbid_filenames = ["re:[invalid"]
`)
	for _, res := range []Result{
		PreCommit(Options{ExplicitCwd: repo, Only: "hygiene"}),
		CI(Options{ExplicitCwd: repo, Only: "hygiene"}),
		EmitBaseline(Options{ExplicitCwd: repo, Only: "hygiene"}),
	} {
		if res.ExitCode != 1 {
			t.Fatalf("expected exit 1 on invalid [gate.hygiene], got %+v", res)
		}
	}
}
