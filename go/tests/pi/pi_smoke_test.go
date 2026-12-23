//go:build pi_e2e

package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func runPiProjectScenario(t *testing.T, scenario string) {
	t.Helper()
	repo := initGitRepo(t, filepath.Join(t.TempDir(), "example repo"))
	limit := 0
	switch scenario {
	case "cap":
		limit = 10
	case "no_retry":
		limit = 1
	}
	tomlBody := "[tests]\ncommand = " + tomlArray([]string{
		pythonExe, "-m", "pytest", "-q", "-p", "no:cacheprovider",
	}) + "\n"
	if limit > 0 {
		tomlBody += "[gate]\nmax_stop_failures = " + strconv.Itoa(limit) + "\n"
	}
	writeFile(t, filepath.Join(repo, ".dfs.toml"), tomlBody)
	writeFile(t, filepath.Join(repo, ".gitignore"), "__pycache__/\n")
	writeFile(t, filepath.Join(repo, "test_fixture.py"), "def test_always_passes():\n    assert True\n")
	runGit(t, repo, "add", ".dfs.toml", ".gitignore", "test_fixture.py")
	runGit(t, repo, "commit", "-m", "test fixture")
	runCandidate(t, repo, 0, "install", "--agent", "pi")
	writeFile(t, filepath.Join(repo, "value.txt"), "1\n")
	runCandidate(t, repo, 0, "run")
	beforeDirty := readState(t, repo)
	if scenario != "verified" {
		writeFile(t, filepath.Join(repo, "value.txt"), "2\n")
	}

	var modelCalls int
	res := runPi(t, repo, filepath.Join(t.TempDir(), "pi-profile"), piEnv(candidateDir(), ""), piOptions{
		onRequest: func(body string, callNum int) error {
			modelCalls++
			if callNum == 2 && scenario == "recover" {
				out, err := runCandidateRaw(repo, "run")
				if err != nil {
					return err
				}
				if out.code != 0 {
					return &exitFailure{out: out}
				}
			}
			return nil
		}})

	// e2e_pi original contract: every stdout line is a non-empty JSON object.
	for _, line := range strings.Split(strings.TrimRight(res.stdout, "\r\n"), "\n") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(strings.TrimRight(line, "\r")), &obj); err != nil || len(obj) == 0 {
			t.Fatalf("Pi stdout line is not a non-empty JSON object: %q (err=%v)", line, err)
		}
	}

	expectedVerdict := "pass"
	if scenario == "stale" || scenario == "cap" || scenario == "no_retry" {
		expectedVerdict = "blocked"
	}
	requirePiVerdict(t, res, expectedVerdict)
	if expectedVerdict == "pass" {
		assertSinglePass(t, res.verdicts, worktreeTreeHash(t, repo))
	}
	expectedCalls := map[string]int{"verified": 1, "recover": 2, "stale": 3, "cap": 4, "no_retry": 1}[scenario]
	if len(res.calls) != expectedCalls || modelCalls != expectedCalls {
		t.Fatalf("scenario %s model calls = %d (seen %d), want %d",
			scenario, len(res.calls), modelCalls, expectedCalls)
	}
	if expectedCalls > 1 {
		requireContains(t, res.calls[1], "does not match the last verified tree", "second model call prompt")
	}
	if scenario == "stale" {
		requireContains(t, res.calls[2], "attempt 2/3", "stale third model call prompt")
	}
	if expectedVerdict == "blocked" {
		state := readState(t, repo)
		if state["fail_count"] != float64(expectedCalls) {
			t.Fatalf("scenario %s fail_count = %v, want %d", scenario, state["fail_count"], expectedCalls)
		}
	}
	if scenario == "cap" {
		requireContains(t, res.calls[3], "attempt 3/10", "cap fourth model call prompt")
		requireContains(t, toString(res.verdicts[0]["reason"]), "attempt 4/10", "cap verdict reason")
	}
	if scenario == "no_retry" {
		requireContains(t, toString(res.verdicts[0]["reason"]), "1 consecutive blocks", "no_retry verdict reason")
	}
	if expectedVerdict == "blocked" {
		wantRetry := scenario == "cap"
		if res.verdicts[0]["retry"] != wantRetry {
			t.Fatalf("scenario %s retry = %v, want %v", scenario, res.verdicts[0]["retry"], wantRetry)
		}
	}
	assertPiSettled(t, res.events)
	finalState := readState(t, repo)
	if scenario == "verified" && !reflect.DeepEqual(finalState, beforeDirty) {
		t.Fatalf("verified scenario changed receipt: before=%v after=%v", beforeDirty, finalState)
	}
	t.Logf("E2 scenario=%s pi=%s host_exit=%d model_calls=%d verdict=%s settled=agent_settled(aborted=false) before_tree=%v after_tree=%v fail_count=%v",
		scenario, piVersion, res.code, len(res.calls), expectedVerdict,
		beforeDirty["tree_hash"], finalState["tree_hash"], finalState["fail_count"])
}

type exitFailure struct {
	out procResult
}

func (e *exitFailure) Error() string {
	return "candidate run failed inside model callback:\n" + e.out.stdout + "\n" + e.out.stderr
}

func TestPiProjectStopHookVerified(t *testing.T) { runPiProjectScenario(t, "verified") }
func TestPiProjectStopHookStale(t *testing.T)    { runPiProjectScenario(t, "stale") }
func TestPiProjectStopHookRecover(t *testing.T)  { runPiProjectScenario(t, "recover") }
func TestPiProjectStopHookCap(t *testing.T)      { runPiProjectScenario(t, "cap") }
func TestPiProjectStopHookNoRetry(t *testing.T)  { runPiProjectScenario(t, "no_retry") }

func TestPiAcceptsZeroConfigFlatPytestReceipt(t *testing.T) {
	repo := initGitRepo(t, filepath.Join(t.TempDir(), "flat repo"))
	writeFile(t, filepath.Join(repo, "calc.py"), "def square(n): return n*n\n")
	writeFile(t, filepath.Join(repo, "test_calc.py"),
		"from calc import square\ndef test_negative(): assert square(-3) == 9\n")
	runCandidate(t, repo, 0, "install", "--agent", "pi")
	before := runCandidate(t, repo, 0, "run")
	requireContains(t, before.stdout, "verified: all @ tree ", "flat pytest receipt scope")

	res := runPi(t, repo, filepath.Join(t.TempDir(), "pi-profile"), piEnv(candidateDir(), ""), piOptions{})
	requirePiVerdict(t, res, "pass")
	assertSinglePass(t, res.verdicts, worktreeTreeHash(t, repo))
	if len(res.calls) != 1 {
		t.Fatalf("flat pytest model calls = %d, want 1", len(res.calls))
	}
	assertPiSettled(t, res.events)
	if _, err := os.Stat(filepath.Join(repo, ".dfs.toml")); !os.IsNotExist(err) {
		t.Fatal(".dfs.toml must not exist for zero-config flat pytest scenario")
	}
}
