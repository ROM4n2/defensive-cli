package reuse

import (
	"reflect"
	"sort"
	"testing"
)

func TestNormalizeEnvDefaultRetainsEveryEntry(t *testing.T) {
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
	want := append([]string(nil), env...)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeEnv default:\n got: %v\nwant: %v", got, want)
	}

	// Windows also preserves drive-directory entries and session variables.
	winEnv := []string{"wt_session=xyz", "ShLvl=5", "MY_TEST_SWITCH=1", "=C:=C:\\repo"}
	wantWin := append([]string(nil), winEnv...)
	sort.Strings(wantWin)
	gotWin := normalizeEnvForOS(winEnv, nil, false, true)
	if !reflect.DeepEqual(gotWin, wantWin) {
		t.Fatalf("windows default must retain all entries: %v", gotWin)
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

func TestFingerprintWithAllowlistExplicitNoiseOptIn(t *testing.T) {
	cands := []Candidate{{Argv: []string{"go", "test", "./..."}, Label: "default"}}
	base := []string{"WT_SESSION=1", "SHLVL=1", "MY_TEST_SWITCH=0"}
	noisy := []string{"WT_SESSION=2", "SHLVL=9", "MY_TEST_SWITCH=0"}
	switched := []string{"WT_SESSION=1", "SHLVL=1", "MY_TEST_SWITCH=1"}

	fpBase := FingerprintWithAllowlist(cands, "go1.27", base, nil, false)
	fpNoisy := FingerprintWithAllowlist(cands, "go1.27", noisy, nil, false)
	fpSwitched := FingerprintWithAllowlist(cands, "go1.27", switched, nil, false)
	if fpBase == "" || fpBase == fpNoisy || fpBase == fpSwitched {
		t.Fatalf("default fingerprints must distinguish every environment change")
	}
	allowlist := []string{"MY_TEST_SWITCH"}
	fpBase = FingerprintWithAllowlist(cands, "go1.27", base, allowlist, true)
	fpNoisy = FingerprintWithAllowlist(cands, "go1.27", noisy, allowlist, true)
	fpSwitched = FingerprintWithAllowlist(cands, "go1.27", switched, allowlist, true)
	if fpBase == "" || fpBase != fpNoisy {
		t.Fatalf("explicit allowlist should permit omission of reviewed noise")
	}
	if fpBase == fpSwitched {
		t.Fatalf("declared test env switch must bust fingerprint")
	}
}

func TestFingerprintWithAllowlistRejectsLegacyPolicyKeys(t *testing.T) {
	cands := []Candidate{{Argv: []string{"go", "test", "./..."}, Label: "default"}}
	env := []string{"TERM=xterm", "MY_TEST_SWITCH=0"}
	legacy := Fingerprint(cands, "tool", []string{"MY_TEST_SWITCH=0"})
	legacyNoNoise := Fingerprint(cands, "tool", env)
	for _, tc := range []struct {
		name string
		keys []string
		set  bool
	}{
		{"full", nil, false},
		{"allowlist", []string{"MY_TEST_SWITCH"}, true},
	} {
		got := FingerprintWithAllowlist(cands, "tool", env, tc.keys, tc.set)
		if got == "" || got == legacy || got == legacyNoNoise {
			t.Errorf("%s reused a legacy fingerprint", tc.name)
		}
	}
	// Even when all present keys overlap, distinct policies must not share evidence.
	full := FingerprintWithAllowlist(cands, "tool", env, nil, false)
	explicit := FingerprintWithAllowlist(cands, "tool", env, []string{"TERM", "MY_TEST_SWITCH"}, true)
	if full == explicit {
		t.Fatalf("full and explicit policies must have distinct fingerprints")
	}
}
