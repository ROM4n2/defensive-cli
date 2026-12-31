package receiptview

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func receiptRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("config", "user.name", "Receipt Test")
	runGit("config", "user.email", "receipt@example.invalid")
	runGit("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "calc.go"), []byte("package calc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "-A")
	runGit("commit", "-qm", "seed")
	return repo
}

func receiptTree(t *testing.T, repo string) string {
	t.Helper()
	tree, ok := git.WorktreeTreeHash(repo)
	if !ok || tree == "" {
		t.Fatal("cannot compute worktree tree hash")
	}
	return tree
}

func receiptStatePath(t *testing.T, repo string) string {
	t.Helper()
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("cannot resolve git dir")
	}
	return storage.StatePath(gitDir)
}

func receiptSave(t *testing.T, repo string, record storage.Record) {
	t.Helper()
	if err := storage.Save(receiptStatePath(t, repo), record); err != nil {
		t.Fatal(err)
	}
}

func TestShowAcceptanceFixtures(t *testing.T) {
	t.Run("targeted pass leaves no full receipt", func(t *testing.T) {
		// A targeted run writes no receipt, so a repo that only ever
		// ran targeted tests has no dfs-state.json at all.
		repo := receiptRepo(t)
		result := Show(Options{ExplicitCwd: repo})
		if result.ExitCode != 0 {
			t.Fatalf("exit=%d reason=%q", result.ExitCode, result.Reason)
		}
		if !strings.Contains(result.Text, "no evidence") {
			t.Fatalf("want no-evidence output, got:\n%s", result.Text)
		}
		if strings.Contains(result.Text, repo) {
			t.Fatalf("output must not contain the absolute worktree path:\n%s", result.Text)
		}
	})

	t.Run("current tree full pass", func(t *testing.T) {
		repo := receiptRepo(t)
		receiptSave(t, repo, storage.Record{
			TreeHash: receiptTree(t, repo), Target: "all",
			VerifiedAt: "2026-12-24T00:00:00+00:00",
			Runner:     "go", Source: "executed", Command: []string{"go", "test", "./..."},
		})
		result := Show(Options{ExplicitCwd: repo})
		if result.ExitCode != 0 {
			t.Fatalf("exit=%d reason=%q", result.ExitCode, result.Reason)
		}
		for _, want := range []string{"scope=all", "runner=go", "source=executed", "command: go test ./...", "receipt: current"} {
			if !strings.Contains(result.Text, want) {
				t.Errorf("output missing %q:\n%s", want, result.Text)
			}
		}
		if strings.Contains(result.Text, "unknown") || strings.Contains(result.Text, "Flow") {
			t.Errorf("fresh receipt must not contain unknown or Flow:\n%s", result.Text)
		}
	})

	t.Run("tree changed after expiry", func(t *testing.T) {
		repo := receiptRepo(t)
		receiptSave(t, repo, storage.Record{
			TreeHash: strings.Repeat("a", 40), Target: "all",
			VerifiedAt: "2026-12-23T00:00:00+00:00",
		})
		result := Show(Options{ExplicitCwd: repo})
		if !strings.Contains(result.Text, "expired") {
			t.Fatalf("want expired output, got:\n%s", result.Text)
		}
	})

	t.Run("matching cache cannot distinguish execution or reuse", func(t *testing.T) {
		repo := receiptRepo(t)
		tree := receiptTree(t, repo)
		receiptSave(t, repo, storage.Record{
			TreeHash: tree, Target: "all",
			VerifiedAt: "2026-12-23T00:00:00+00:00",
		})
		gitDir, ok := git.Dir(repo)
		if !ok {
			t.Fatal("cannot resolve git dir")
		}
		if err := storage.SaveLastPass(storage.LastPassPath(gitDir), storage.LastPassRecord{
			Schema: 1, Tree: tree, Fingerprint: "fp", VerifiedAt: "2026-12-23T00:00:00+00:00",
		}); err != nil {
			t.Fatal(err)
		}
		result := Show(Options{ExplicitCwd: repo})
		if !strings.Contains(result.Text, "source=unknown") || !strings.Contains(result.Text, "matching last-pass metadata") {
			t.Fatalf("want matching metadata but unknown source, got:\n%s", result.Text)
		}
	})

	t.Run("no receipt and corrupt receipt both show no evidence", func(t *testing.T) {
		repo := receiptRepo(t)
		result := Show(Options{ExplicitCwd: repo})
		if !strings.Contains(result.Text, "no evidence") {
			t.Fatalf("missing receipt must show no evidence, got:\n%s", result.Text)
		}
		if err := os.WriteFile(receiptStatePath(t, repo), []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		result = Show(Options{ExplicitCwd: repo})
		if result.ExitCode != 0 || !strings.Contains(result.Text, "no evidence") {
			t.Fatalf("corrupt receipt must show no evidence with exit 0, got exit=%d:\n%s", result.ExitCode, result.Text)
		}
	})

	t.Run("markdown export is pasteable and path-free", func(t *testing.T) {
		repo := receiptRepo(t)
		receiptSave(t, repo, storage.Record{
			TreeHash: receiptTree(t, repo), Target: "all",
			VerifiedAt: "2026-12-24T00:00:00+00:00",
		})
		result := Show(Options{ExplicitCwd: repo, Markdown: true})
		if !strings.Contains(result.Text, "## dfs-cli receipt") {
			t.Fatalf("want markdown heading, got:\n%s", result.Text)
		}
		if strings.Contains(result.Text, repo) {
			t.Fatalf("markdown must not contain the absolute worktree path:\n%s", result.Text)
		}
	})
}

func TestShowOutsideGitRepoIsBlocked(t *testing.T) {
	dir := t.TempDir()
	result := Show(Options{ExplicitCwd: dir})
	if result.ExitCode != 1 || result.Reason == "" || result.Action == "" {
		t.Fatalf("want blocked result with reason/action, got %+v", result)
	}
}

func TestFormatFlag(t *testing.T) {
	if fmtOut, err := FormatFlag("markdown"); err != nil || fmtOut != FormatMarkdown {
		t.Errorf("markdown: %v, %v", fmtOut, err)
	}
	if fmtOut, err := FormatFlag("md"); err != nil || fmtOut != FormatMarkdown {
		t.Errorf("md: %v, %v", fmtOut, err)
	}
	if fmtOut, err := FormatFlag("text"); err != nil || fmtOut != FormatText {
		t.Errorf("text: %v, %v", fmtOut, err)
	}
	if fmtOut, err := FormatFlag("json"); err != nil || fmtOut != FormatJSON {
		t.Errorf("json: %v, %v", fmtOut, err)
	}
	if _, err := FormatFlag("yaml"); err == nil {
		t.Error("yaml must be rejected")
	}
}

func TestShowJSONRedactionAndZeroObjectWrites(t *testing.T) {
	listObjects := func(t *testing.T, repo string) string {
		t.Helper()
		gd, ok := git.Dir(repo)
		if !ok {
			t.Fatal("missing git dir")
		}
		var names []string
		err := filepath.WalkDir(filepath.Join(gd, "objects"), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				rel, relErr := filepath.Rel(gd, path)
				if relErr != nil {
					return relErr
				}
				names = append(names, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(names)
		return strings.Join(names, "\n")
	}

	t.Run("no evidence JSON", func(t *testing.T) {
		repo := receiptRepo(t)
		res := Show(Options{ExplicitCwd: repo, Format: FormatJSON})
		if res.ExitCode != 0 {
			t.Fatalf("exit=%d reason=%q", res.ExitCode, res.Reason)
		}
		var parsed receipt.JSONView
		if err := json.Unmarshal([]byte(res.Text), &parsed); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, res.Text)
		}
		if parsed.SchemaVersion != 1 || !parsed.ReadOnly || parsed.Status != "no_evidence" || parsed.StopEvidence.IsStopPass {
			t.Fatalf("unexpected JSON: %+v", parsed)
		}
		if strings.Contains(res.Text, repo) {
			t.Fatalf("JSON leaked absolute worktree path:\n%s", res.Text)
		}
	})

	t.Run("current full and expired impact JSON with zero object writes", func(t *testing.T) {
		repo := receiptRepo(t)
		tree := receiptTree(t, repo)
		secretCmd := "synthetic-secret-flag"
		receiptSave(t, repo, storage.Record{
			TreeHash:   tree,
			Target:     "all",
			VerifiedAt: "2026-12-24T00:00:00+00:00",
			Runner:     "go",
			Source:     "executed",
			Command:    []string{"go", "test", "./...", secretCmd},
		})
		cur := Show(Options{ExplicitCwd: repo, Format: FormatJSON})
		if cur.ExitCode != 0 {
			t.Fatalf("exit=%d reason=%q", cur.ExitCode, cur.Reason)
		}
		if strings.Contains(cur.Text, secretCmd) || strings.Contains(cur.Text, repo) {
			t.Fatalf("JSON leaked sensitive text:\n%s", cur.Text)
		}
		var curView receipt.JSONView
		if err := json.Unmarshal([]byte(cur.Text), &curView); err != nil {
			t.Fatal(err)
		}
		if curView.Status != "current" || curView.Scope != "full" || curView.CommandStatus != "recorded" || curView.StopEvidence.IsStopPass {
			t.Fatalf("unexpected current JSON: %+v", curView)
		}

		// Dirty repo + impact summary must NOT write any new objects to .git/objects/.
		if err := os.WriteFile(filepath.Join(repo, "calc.go"), []byte("package calc\nvar X = 2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "extra.go"), []byte("package calc\nvar Y = 3\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		receiptSave(t, repo, storage.Record{
			TreeHash:     tree,
			Target:       "impact:1/4",
			VerifiedAt:   "2026-12-24T00:00:00+00:00",
			Runner:       "go",
			Source:       "mixed",
			BaselineTree: strings.Repeat("b", 40),
			ImpactSummary: &storage.ImpactSummary{
				Ran: 1, Reused: 3, Total: 4,
				Units: []string{"internal/private"}, Triggers: []string{"private-e2e"},
			},
		})
		beforeObjs := listObjects(t, repo)
		exp := Show(Options{ExplicitCwd: repo, Format: FormatJSON})
		afterObjs := listObjects(t, repo)
		if beforeObjs != afterObjs {
			t.Fatalf("receipt --json wrote to .git/objects/!\nbefore: %s\nafter:  %s", beforeObjs, afterObjs)
		}
		if exp.ExitCode != 0 {
			t.Fatalf("exit=%d reason=%q", exp.ExitCode, exp.Reason)
		}
		for _, forbidden := range []string{"internal/private", "private-e2e", repo} {
			if strings.Contains(exp.Text, forbidden) {
				t.Fatalf("impact JSON leaked %q:\n%s", forbidden, exp.Text)
			}
		}
		var expView receipt.JSONView
		if err := json.Unmarshal([]byte(exp.Text), &expView); err != nil {
			t.Fatal(err)
		}
		if expView.Status != "expired" || expView.Scope != "impact" || expView.ImpactSummary == nil || expView.ImpactSummary.UnitsCount != 1 || expView.ImpactSummary.TriggersCount != 1 {
			t.Fatalf("unexpected impact JSON: %+v", expView)
		}
	})
}

func TestShowNoTreeSkipsWorktreeHashing(t *testing.T) {
	listObjects := func(t *testing.T, gd string) string {
		t.Helper()
		var names []string
		err := filepath.WalkDir(filepath.Join(gd, "objects"), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				rel, relErr := filepath.Rel(gd, path)
				if relErr != nil {
					return relErr
				}
				names = append(names, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(names)
		return strings.Join(names, "\n")
	}

	repo := receiptRepo(t)
	tree := receiptTree(t, repo)
	receiptSave(t, repo, storage.Record{
		TreeHash:   tree,
		Target:     "all",
		VerifiedAt: "2026-12-24T00:00:00+00:00",
		Runner:     "go",
		Source:     "executed",
		Command:    []string{"go", "test", "./..."},
	})
	gd, ok := git.Dir(repo)
	if !ok {
		t.Fatal("cannot resolve git dir")
	}
	if err := os.WriteFile(filepath.Join(gd, "index"), []byte("corrupt-index"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Normal mode tries to hash the worktree, fails on corrupt index, and fails closed.
	normalRes := Show(Options{ExplicitCwd: repo, Format: FormatJSON})
	if normalRes.ExitCode != 0 {
		t.Fatalf("normal exit=%d reason=%q", normalRes.ExitCode, normalRes.Reason)
	}
	var normalJSON receipt.JSONView
	if err := json.Unmarshal([]byte(normalRes.Text), &normalJSON); err != nil {
		t.Fatalf("invalid normal JSON: %v\n%s", err, normalRes.Text)
	}
	if normalJSON.Status != "unknown" || normalJSON.TreeChecked || normalJSON.CommandStatus != "unknown" {
		t.Fatalf("unexpected normal JSON with corrupt index: %+v", normalJSON)
	}

	// --no-tree skips live worktree tree hashing and returns stored metadata with zero object writes.
	beforeObjs := listObjects(t, gd)
	noTreeRes := Show(Options{ExplicitCwd: repo, Format: FormatJSON, NoTree: true})
	afterObjs := listObjects(t, gd)
	if beforeObjs != afterObjs {
		t.Fatalf("receipt --no-tree wrote to .git/objects/!\nbefore: %s\nafter:  %s", beforeObjs, afterObjs)
	}
	if noTreeRes.ExitCode != 0 {
		t.Fatalf("no-tree exit=%d reason=%q", noTreeRes.ExitCode, noTreeRes.Reason)
	}
	var noTreeJSON receipt.JSONView
	if err := json.Unmarshal([]byte(noTreeRes.Text), &noTreeJSON); err != nil {
		t.Fatalf("invalid no-tree JSON: %v\n%s", err, noTreeRes.Text)
	}
	if noTreeJSON.Status != "unknown" || noTreeJSON.TreeChecked || noTreeJSON.Tree != "" || noTreeJSON.ReceiptTree == "" {
		t.Fatalf("unexpected no-tree JSON header: %+v", noTreeJSON)
	}
	if noTreeJSON.Scope != "full" || noTreeJSON.CommandStatus != "recorded" {
		t.Fatalf("unexpected no-tree JSON metadata: %+v", noTreeJSON)
	}
	if noTreeJSON.StopEvidence.MatchesCurrentTree || noTreeJSON.StopEvidence.IsStopPass || !strings.Contains(noTreeJSON.StopEvidence.Note, "--no-tree") {
		t.Fatalf("unexpected no-tree JSON stop_evidence: %+v", noTreeJSON.StopEvidence)
	}

	for _, f := range []OutputFormat{FormatText, FormatMarkdown} {
		res := Show(Options{ExplicitCwd: repo, Format: f, NoTree: true})
		if res.ExitCode != 0 || !strings.Contains(res.Text, "not checked (--no-tree)") {
			t.Fatalf("format=%v exit=%d missing --no-tree marker:\n%s", f, res.ExitCode, res.Text)
		}
	}
}

func TestShowDoesNotModifyReceiptCacheOrIndex(t *testing.T) {
	repo := receiptRepo(t)
	tree := receiptTree(t, repo)
	timestamp := "2026-12-23T00:00:00+00:00"
	receiptSave(t, repo, storage.Record{TreeHash: tree, Target: "all", VerifiedAt: timestamp})
	gd, ok := git.Dir(repo)
	if !ok {
		t.Fatal("missing git dir")
	}
	lastPass := storage.LastPassPath(gd)
	if err := storage.SaveLastPass(lastPass, storage.LastPassRecord{Schema: 1, Tree: tree, Fingerprint: "fp", VerifiedAt: timestamp}); err != nil {
		t.Fatal(err)
	}
	files := []string{receiptStatePath(t, repo), lastPass, filepath.Join(gd, "index")}
	before := map[string][]byte{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		before[file] = data
	}
	for _, markdown := range []bool{false, true} {
		if result := Show(Options{ExplicitCwd: repo, Markdown: markdown}); result.ExitCode != 0 {
			t.Fatalf("viewer failed: %+v", result)
		}
	}
	for _, file := range files {
		after, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(after, before[file]) {
			t.Fatalf("viewer modified %s: %v", filepath.Base(file), err)
		}
	}
}

func TestShowConfigErrorDoesNotExposeRawInput(t *testing.T) {
	repo := receiptRepo(t)
	private := "synthetic_private_config_key"
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte(private+" = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := Show(Options{ExplicitCwd: repo, Markdown: true})
	if result.ExitCode != 1 || strings.Contains(result.Reason, private) {
		t.Fatalf("raw config leaked in failure: %+v", result)
	}
}

func TestShowRendersImpactProvenance(t *testing.T) {
	repo := receiptRepo(t)
	tree := receiptTree(t, repo)
	base := strings.Repeat("b", 40)
	receiptSave(t, repo, storage.Record{
		TreeHash:     tree,
		Target:       "impact:2/10",
		VerifiedAt:   "2026-12-24T00:00:00+00:00",
		Source:       "mixed",
		BaselineTree: base,
		ImpactSummary: &storage.ImpactSummary{
			Ran:      2,
			Reused:   8,
			Total:    10,
			Units:    []string{"internal/config", "internal/storage"},
			Triggers: []string{"e2e-cli"},
		},
	})
	textRes := Show(Options{ExplicitCwd: repo})
	if textRes.ExitCode != 0 {
		t.Fatalf("text exit=%d reason=%q", textRes.ExitCode, textRes.Reason)
	}
	for _, want := range []string{"scope=impact:2/10", "source=mixed", "baseline: " + base[:10], "impact: ran=2 reused=8 total=10", "impact_units: internal/config, internal/storage", "impact_triggers: e2e-cli"} {
		if !strings.Contains(textRes.Text, want) {
			t.Errorf("text missing %q:\n%s", want, textRes.Text)
		}
	}
	mdRes := Show(Options{ExplicitCwd: repo, Markdown: true})
	if mdRes.ExitCode != 0 {
		t.Fatalf("markdown exit=%d reason=%q", mdRes.ExitCode, mdRes.Reason)
	}
	for _, want := range []string{"impact (impact:2/10)", "source | mixed", base[:10], "ran=2 reused=8 total=10"} {
		if !strings.Contains(mdRes.Text, want) {
			t.Errorf("markdown missing %q:\n%s", want, mdRes.Text)
		}
	}
	for _, forbidden := range []string{"internal/config", "e2e-cli"} {
		if strings.Contains(mdRes.Text, forbidden) {
			t.Errorf("markdown leaked %q:\n%s", forbidden, mdRes.Text)
		}
	}
}

func TestShowLinkedWorktreeDeduplicatesWorktreeID(t *testing.T) {
	repo := receiptRepo(t)
	linked := filepath.Join(t.TempDir(), "wt-alpha")
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-b", "feat/wt-alpha", linked)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	res := Show(Options{ExplicitCwd: linked})
	if res.ExitCode != 0 {
		t.Fatalf("Show linked worktree failed: %+v", res)
	}
	if strings.Contains(res.Text, "wt-alpha/wt-alpha") {
		t.Fatalf("worktree ID duplicated segment:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "worktree: wt-alpha @ HEAD ") {
		t.Fatalf("expected clean worktree ID:\n%s", res.Text)
	}
}
