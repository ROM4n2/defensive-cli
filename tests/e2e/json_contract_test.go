package e2e

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func listObjectFiles(t *testing.T, repo string) []string {
	t.Helper()
	raw := strings.TrimSpace(runGit(t, repo, "rev-parse", "--git-path", "objects").Stdout)
	objDir := raw
	if !filepath.IsAbs(objDir) {
		objDir = filepath.Join(repo, objDir)
	}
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
	return files
}

func TestReadOnlyJSONContracts(t *testing.T) {
	e2eParallel(t)
	opts := []cliOption{withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...), withTimeout(180 * time.Second)}

	t.Run("receipt stats events happy path and zero object writes", func(t *testing.T) {
		repo := initRepo(t, filepath.Join(t.TempDir(), "json-contract"))
		writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/jsoncontract\n\ngo 1.26\n")
		writeFile(t, filepath.Join(repo, "calc.go"), "package jsoncontract\nfunc Add(a, b int) int { return a + b }\n")
		writeFile(t, filepath.Join(repo, "calc_test.go"), "package jsoncontract\nimport \"testing\"\nfunc TestAdd(t *testing.T) { if Add(1,2)!=3 { t.Fatal() } }\n")
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-qm", "seed")

		// 1. Fresh repo: no_evidence, absent stats, empty events.
		for _, argv := range [][]string{{"receipt", "--json"}, {"receipt", "--format", "json"}} {
			res := runCLI(t, repo, 0, argv, opts...)
			if res.Stderr != "" {
				t.Fatalf("%v unexpected stderr: %q", argv, res.Stderr)
			}
			var payload struct {
				SchemaVersion int    `json:"schema_version"`
				ReadOnly      bool   `json:"read_only"`
				HasReceipt    bool   `json:"has_receipt"`
				Status        string `json:"status"`
				StopEvidence  struct {
					IsStopPass bool `json:"is_stop_pass"`
				} `json:"stop_evidence"`
			}
			if err := json.Unmarshal([]byte(res.Stdout), &payload); err != nil {
				t.Fatalf("%v invalid JSON: %v\n%s", argv, err, res.Stdout)
			}
			if payload.SchemaVersion != 1 || !payload.ReadOnly || payload.HasReceipt || payload.Status != "no_evidence" || payload.StopEvidence.IsStopPass {
				t.Fatalf("%v unexpected payload: %+v", argv, payload)
			}
		}

		absentStats := runCLI(t, repo, 0, []string{"inspect", "--stats", "--json"}, opts...)
		if strings.Contains(absentStats.Stdout, "[NEXT]") || absentStats.Stderr != "" {
			t.Fatalf("unexpected absent stats output: out=%q err=%q", absentStats.Stdout, absentStats.Stderr)
		}
		var statsAbsent struct {
			SchemaVersion int                 `json:"schema_version"`
			ReadOnly      bool                `json:"read_only"`
			Status        string              `json:"status"`
			Rates         map[string]*float64 `json:"rates"`
			Fallbacks     map[string]int      `json:"fallbacks"`
			Recent        []map[string]any    `json:"recent"`
		}
		if err := json.Unmarshal([]byte(absentStats.Stdout), &statsAbsent); err != nil {
			t.Fatalf("invalid absent stats JSON: %v\n%s", err, absentStats.Stdout)
		}
		if statsAbsent.SchemaVersion != 1 || !statsAbsent.ReadOnly || statsAbsent.Status != "absent" || statsAbsent.Fallbacks == nil || statsAbsent.Recent == nil {
			t.Fatalf("unexpected absent stats payload: %+v", statsAbsent)
		}
		for _, k := range []string{"reuse", "impact", "unit_reuse"} {
			if statsAbsent.Rates[k] != nil {
				t.Fatalf("expected nil rate for %s, got %v", k, statsAbsent.Rates[k])
			}
		}

		emptyEvents := runCLI(t, repo, 0, []string{"inspect", "--events", "--json"}, opts...)
		if strings.Contains(emptyEvents.Stdout, "[NEXT]") || emptyEvents.Stderr != "" {
			t.Fatalf("unexpected empty events output: out=%q err=%q", emptyEvents.Stdout, emptyEvents.Stderr)
		}
		var eventsEmpty struct {
			SchemaVersion int              `json:"schema_version"`
			ReadOnly      bool             `json:"read_only"`
			Count         int              `json:"count"`
			Events        []map[string]any `json:"events"`
		}
		if err := json.Unmarshal([]byte(emptyEvents.Stdout), &eventsEmpty); err != nil {
			t.Fatalf("invalid empty events JSON: %v\n%s", err, emptyEvents.Stdout)
		}
		if eventsEmpty.SchemaVersion != 1 || !eventsEmpty.ReadOnly || eventsEmpty.Count != 0 || eventsEmpty.Events == nil {
			t.Fatalf("unexpected empty events payload: %+v", eventsEmpty)
		}

		// 2. Real run produces current receipt JSON (redacted) and stats status="ok".
		runCLI(t, repo, 0, []string{"run"}, opts...)

		curRes := runCLI(t, repo, 0, []string{"receipt", "--json"}, opts...)
		if strings.Contains(curRes.Stdout, "go test") || strings.Contains(curRes.Stdout, repo) {
			t.Fatalf("receipt --json leaked raw command or repo path:\n%s", curRes.Stdout)
		}
		var cur struct {
			Status        string `json:"status"`
			Scope         string `json:"scope"`
			CommandStatus string `json:"command_status"`
			StopEvidence  struct {
				MatchesCurrentTree bool `json:"matches_current_tree"`
				IsStopPass         bool `json:"is_stop_pass"`
			} `json:"stop_evidence"`
		}
		if err := json.Unmarshal([]byte(curRes.Stdout), &cur); err != nil {
			t.Fatalf("invalid current receipt JSON: %v\n%s", err, curRes.Stdout)
		}
		if cur.Status != "current" || cur.Scope != "full" || cur.CommandStatus != "recorded" || !cur.StopEvidence.MatchesCurrentTree || cur.StopEvidence.IsStopPass {
			t.Fatalf("unexpected current receipt JSON: %+v", cur)
		}

		okStats := runCLI(t, repo, 0, []string{"inspect", "--stats", "--json"}, opts...)
		var statsOK struct {
			Status string `json:"status"`
			Totals struct {
				Runs int `json:"runs"`
			} `json:"totals"`
			Recent []map[string]any `json:"recent"`
		}
		if err := json.Unmarshal([]byte(okStats.Stdout), &statsOK); err != nil {
			t.Fatalf("invalid ok stats JSON: %v\n%s", err, okStats.Stdout)
		}
		if statsOK.Status != "ok" || statsOK.Totals.Runs < 1 || len(statsOK.Recent) < 1 {
			t.Fatalf("unexpected ok stats JSON: %+v", statsOK)
		}

		// 3. Modify + add untracked file -> expired, and ZERO new files written to .git/objects/.
		writeFile(t, filepath.Join(repo, "calc.go"), "package jsoncontract\nfunc Add(a, b int) int { return a + b + 0 }\n")
		writeFile(t, filepath.Join(repo, "extra.txt"), "untracked-payload\n")
		objsBefore := listObjectFiles(t, repo)
		expRes := runCLI(t, repo, 0, []string{"receipt", "--json"}, opts...)
		objsAfter := listObjectFiles(t, repo)
		if strings.Join(objsBefore, "\n") != strings.Join(objsAfter, "\n") {
			t.Fatalf("receipt --json wrote to .git/objects/\nbefore: %v\nafter:  %v", objsBefore, objsAfter)
		}
		var exp struct {
			Status       string `json:"status"`
			StopEvidence struct {
				MatchesCurrentTree bool `json:"matches_current_tree"`
				IsStopPass         bool `json:"is_stop_pass"`
			} `json:"stop_evidence"`
		}
		if err := json.Unmarshal([]byte(expRes.Stdout), &exp); err != nil {
			t.Fatal(err)
		}
		if exp.Status != "expired" || exp.StopEvidence.MatchesCurrentTree || exp.StopEvidence.IsStopPass {
			t.Fatalf("unexpected expired receipt JSON: %+v", exp)
		}

		// 3b. --no-tree skips live tree hashing, leaves .git/objects/ untouched, and returns stored metadata.
		ntObjsBefore := listObjectFiles(t, repo)
		ntRes := runCLI(t, repo, 0, []string{"receipt", "--json", "--no-tree"}, opts...)
		ntObjsAfter := listObjectFiles(t, repo)
		if ntRes.Stderr != "" {
			t.Fatalf("receipt --json --no-tree unexpected stderr: %q", ntRes.Stderr)
		}
		if strings.Join(ntObjsBefore, "\n") != strings.Join(ntObjsAfter, "\n") {
			t.Fatalf("receipt --json --no-tree wrote to .git/objects/\nbefore: %v\nafter:  %v", ntObjsBefore, ntObjsAfter)
		}
		if strings.Contains(ntRes.Stdout, "go test") || strings.Contains(ntRes.Stdout, repo) {
			t.Fatalf("receipt --json --no-tree leaked raw command or repo path:\n%s", ntRes.Stdout)
		}
		var nt struct {
			SchemaVersion int    `json:"schema_version"`
			ReadOnly      bool   `json:"read_only"`
			Tree          string `json:"tree"`
			TreeChecked   bool   `json:"tree_checked"`
			ReceiptTree   string `json:"receipt_tree"`
			Status        string `json:"status"`
			Scope         string `json:"scope"`
			CommandStatus string `json:"command_status"`
			StopEvidence  struct {
				MatchesCurrentTree bool `json:"matches_current_tree"`
				IsStopPass         bool `json:"is_stop_pass"`
			} `json:"stop_evidence"`
		}
		if err := json.Unmarshal([]byte(ntRes.Stdout), &nt); err != nil {
			t.Fatalf("invalid --no-tree receipt JSON: %v\n%s", err, ntRes.Stdout)
		}
		if nt.SchemaVersion != 1 || !nt.ReadOnly || nt.TreeChecked || nt.Tree != "" || nt.ReceiptTree == "" || nt.Status != "unknown" || nt.Scope != "full" || nt.CommandStatus != "recorded" || nt.StopEvidence.MatchesCurrentTree || nt.StopEvidence.IsStopPass {
			t.Fatalf("unexpected --no-tree receipt JSON: %+v", nt)
		}

		// 4. Linked worktree -> clean worktree ID (no host path), zero object writes.
		linked := filepath.Join(t.TempDir(), "wt-json")
		runGit(t, repo, "worktree", "add", "-q", "-b", "feat/wt-json", linked)
		writeFile(t, filepath.Join(linked, "dirty.txt"), "wt-untracked\n")
		wtObjsBefore := listObjectFiles(t, linked)
		wtRes := runCLI(t, linked, 0, []string{"receipt", "--json"}, opts...)
		wtObjsAfter := listObjectFiles(t, linked)
		if strings.Join(wtObjsBefore, "\n") != strings.Join(wtObjsAfter, "\n") {
			t.Fatalf("linked worktree receipt --json wrote to objects/\nbefore: %v\nafter:  %v", wtObjsBefore, wtObjsAfter)
		}
		if strings.Contains(wtRes.Stdout, linked) || !strings.Contains(wtRes.Stdout, `"worktree": "wt-json"`) {
			t.Fatalf("unexpected linked worktree JSON:\n%s", wtRes.Stdout)
		}
	})

	t.Run("broken config corrupt stats and events JSON", func(t *testing.T) {
		repo := initRepo(t, filepath.Join(t.TempDir(), "json-broken"))
		gitDir := strings.TrimSpace(runGit(t, repo, "rev-parse", "--absolute-git-dir").Stdout)
		writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\nunknown_future_key = true\n")
		badRun := runCLI(t, repo, 1, []string{"run"}, opts...)
		requireTwoLineBlock(t, badRun.Stderr)

		corruptBody := "{corrupt-stats-body"
		statsPath := filepath.Join(gitDir, "dfs-run-stats.json")
		if err := os.WriteFile(statsPath, []byte(corruptBody), 0o600); err != nil {
			t.Fatal(err)
		}
		statsRes := runCLI(t, repo, 0, []string{"inspect", "--stats", "--json"}, opts...)
		var s struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal([]byte(statsRes.Stdout), &s); err != nil {
			t.Fatalf("invalid corrupt stats JSON: %v\n%s", err, statsRes.Stdout)
		}
		if s.Status != "corrupt" {
			t.Fatalf("want status=corrupt, got %+v", s)
		}
		if after, err := os.ReadFile(statsPath); err != nil || string(after) != corruptBody {
			t.Fatalf("inspect --stats --json mutated corrupt stats file: err=%v body=%q", err, after)
		}

		eventsRes := runCLI(t, repo, 0, []string{"inspect", "--events", "--json"}, opts...)
		var ev struct {
			Count  int `json:"count"`
			Events []struct {
				Timestamp string `json:"timestamp"`
				Kind      string `json:"kind"`
				Command   string `json:"command"`
				Version   string `json:"version"`
				Detail    string `json:"detail"`
			} `json:"events"`
		}
		if err := json.Unmarshal([]byte(eventsRes.Stdout), &ev); err != nil {
			t.Fatalf("invalid events JSON: %v\n%s", err, eventsRes.Stdout)
		}
		if ev.Count < 1 || len(ev.Events) < 1 || ev.Events[0].Kind == "" || ev.Events[0].Timestamp == "" || ev.Events[0].Command == "" || ev.Events[0].Version == "" || ev.Events[0].Detail == "" {
			t.Fatalf("unexpected events JSON: %+v", ev)
		}
	})

	t.Run("outside git repo error contract", func(t *testing.T) {
		plain := t.TempDir()
		for _, argv := range [][]string{
			{"receipt", "--json"},
			{"inspect", "--impact", "--json"},
			{"inspect", "--stats", "--json"},
			{"inspect", "--events", "--json"},
		} {
			res := runCLI(t, plain, 1, argv, opts...)
			if res.Stdout != "" {
				t.Errorf("%v outside repo must emit empty stdout, got %q", argv, res.Stdout)
			}
			requireTwoLineBlock(t, res.Stderr)
		}
	})
}
