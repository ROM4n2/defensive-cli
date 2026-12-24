package reuse

import (
	"reflect"
	"testing"
)

func TestNormalizeEnvDefaultStripsOnlyAuditedNoise(t *testing.T) {
	env := []string{
		"PWD=/tmp/a",
		"OLDPWD=/tmp/b",
		"SHLVL=2",
		"TERM=xterm-256color",
		"TERM_PROGRAM=vscode",
		"TERM_PROGRAM_VERSION=1.99",
		"WT_SESSION=abc-123",
		"WT_PROFILE_ID=def-456",
		"COLORTERM=truecolor",
		"LINES=40",
		"COLUMNS=120",
		"PS1=$ ",
		"_=/usr/bin/go",
		"MY_TEST_SWITCH=1",
		"DFS_CUSTOM=yes",
		"GOOS=linux",
		"CGO_ENABLED=0",
		"CI=1",
	}
	got := NormalizeEnv(env, nil)
	want := []string{"CGO_ENABLED=0", "CI=1", "DFS_CUSTOM=yes", "GOOS=linux", "MY_TEST_SWITCH=1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeEnv default:\n got: %v\nwant: %v", got, want)
	}

	// Windows case-insensitive noise matching.
	winEnv := []string{"wt_session=xyz", "ShLvl=5", "MY_TEST_SWITCH=1"}
	gotWin := normalizeEnvForOS(winEnv, nil, false, true)
	if !reflect.DeepEqual(gotWin, []string{"MY_TEST_SWITCH=1"}) {
		t.Fatalf("windows noise strip failed: %v", gotWin)
	}
}

func TestNormalizeEnvAllowlistForcesMandatoryKeys(t *testing.T) {
	env := []string{
		"MY_FLAG=on",
		"OTHER_NOISE=123",
		"GOPATH=/go",
		"GOFLAGS=-mod=readonly",
		"CGO_ENABLED=1",
		"CC=clang",
		"CXX=clang++",
		"CI=true",
		"GITHUB_ACTIONS=true",
		"TF_BUILD=True",
		"BUILD_BUILDID=42",
	}
	got := NormalizeEnvWithMode(env, []string{"MY_FLAG"}, true)
	want := []string{
		"BUILD_BUILDID=42",
		"CC=clang",
		"CGO_ENABLED=1",
		"CI=true",
		"CXX=clang++",
		"GITHUB_ACTIONS=true",
		"GOFLAGS=-mod=readonly",
		"GOPATH=/go",
		"MY_FLAG=on",
		"TF_BUILD=True",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("allowlist env:\n got: %v\nwant: %v", got, want)
	}

	// Explicit empty allowlist still retains mandatory toolchain & CI keys.
	empty := NormalizeEnvWithMode(env, nil, true)
	for _, must := range []string{"GOPATH=/go", "CGO_ENABLED=1", "CC=clang", "CI=true", "GITHUB_ACTIONS=true"} {
		found := false
		for _, item := range empty {
			if item == must {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("empty allowlist dropped mandatory key %s: %v", must, empty)
		}
	}
}

func TestFingerprintWithAllowlistNoiseVsSwitch(t *testing.T) {
	cands := []Candidate{{Argv: []string{"go", "test", "./..."}, Label: "default"}}
	base := []string{"WT_SESSION=1", "SHLVL=1", "MY_TEST_SWITCH=0"}
	noisy := []string{"WT_SESSION=2", "SHLVL=9", "MY_TEST_SWITCH=0"}
	switched := []string{"WT_SESSION=1", "SHLVL=1", "MY_TEST_SWITCH=1"}

	fpBase := FingerprintWithAllowlist(cands, "go1.27", base, nil, false)
	fpNoisy := FingerprintWithAllowlist(cands, "go1.27", noisy, nil, false)
	fpSwitched := FingerprintWithAllowlist(cands, "go1.27", switched, nil, false)
	if fpBase == "" || fpBase != fpNoisy {
		t.Fatalf("terminal noise must not bust fingerprint: base=%s noisy=%s", fpBase, fpNoisy)
	}
	if fpBase == fpSwitched {
		t.Fatalf("undeclared test env switch must bust fingerprint: %s", fpBase)
	}
}
