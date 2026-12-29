package reuse

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"runtime"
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
	got := normalizeEnvForOS(env, nil, false, false)
	want := append([]string(nil), env...)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeEnv default (linux):\n got: %v\nwant: %v", got, want)
	}

	// Windows preserves drive-directory entries and session variables while canonicalizing keys to uppercase.
	winEnv := []string{"wt_session=xyz", "ShLvl=5", "MY_TEST_SWITCH=1", "=C:=C:\\repo"}
	wantWin := []string{"=C:=C:\\repo", "MY_TEST_SWITCH=1", "SHLVL=5", "WT_SESSION=xyz"}
	gotWin := normalizeEnvForOS(winEnv, nil, false, true)
	if !reflect.DeepEqual(gotWin, wantWin) {
		t.Fatalf("windows default must canonicalize keys and retain all entries:\n got: %v\nwant: %v", gotWin, wantWin)
	}
}

func TestNormalizeEnvWindowsKeyCaseCanonicalization(t *testing.T) {
	cands := []Candidate{{Argv: []string{"go", "test", "./..."}, Label: "default"}}

	// Windows: Path=C:\a and PATH=C:\a produce identical normalized env and fingerprint.
	winLower := normalizeEnvForOS([]string{`Path=C:\a`, `=d:=D:\work`}, nil, false, true)
	winUpper := normalizeEnvForOS([]string{`PATH=C:\a`, `=D:=D:\work`}, nil, false, true)
	wantWin := []string{`=D:=D:\work`, `PATH=C:\a`}
	if !reflect.DeepEqual(winLower, wantWin) || !reflect.DeepEqual(winUpper, wantWin) {
		t.Fatalf("windows canonicalization mismatch:\n lower: %v\n upper: %v\n  want: %v", winLower, winUpper, wantWin)
	}
	if Fingerprint(cands, "go1.24", winLower) != Fingerprint(cands, "go1.24", winUpper) {
		t.Fatalf("windows Path vs PATH must produce identical fingerprint")
	}

	// Windows: value case change (C:\a vs C:\A) still mismatches!
	winValCase := normalizeEnvForOS([]string{`Path=C:\A`, `=d:=d:\work`}, nil, false, true)
	wantValCase := []string{`=D:=d:\work`, `PATH=C:\A`}
	if !reflect.DeepEqual(winValCase, wantValCase) {
		t.Fatalf("windows value case must be preserved:\n got: %v\nwant: %v", winValCase, wantValCase)
	}
	if Fingerprint(cands, "go1.24", winLower) == Fingerprint(cands, "go1.24", winValCase) {
		t.Fatalf("windows value case change must mismatch fingerprint")
	}

	// Windows hidden drive-directory entries without second '=' stay intact.
	if got := canonicalizeEnvEntry("=orphan", true); got != "=orphan" {
		t.Fatalf("expected malformed leading-= entry preserved, got %q", got)
	}

	// Linux/macOS stays case-sensitive.
	linLower := normalizeEnvForOS([]string{`Path=C:\a`}, nil, false, false)
	linUpper := normalizeEnvForOS([]string{`PATH=C:\a`}, nil, false, false)
	if reflect.DeepEqual(linLower, linUpper) {
		t.Fatalf("non-Windows must keep keys case-sensitive: %v vs %v", linLower, linUpper)
	}
	if Fingerprint(cands, "go1.24", linLower) == Fingerprint(cands, "go1.24", linUpper) {
		t.Fatalf("non-Windows Path vs PATH must produce distinct fingerprints")
	}
}

func TestEnvFingerprintRegression115(t *testing.T) {
	cands := []Candidate{{Argv: []string{"go", "test", "./..."}, Label: "default"}}
	nodeCmd := []string{"npm", "test"}
	nodeTools := NodeToolInputs{Adapter: "vitest", NodeVersion: "v22", RunnerVersion: "3.0", PackageJSON: "pkg"}
	pyCmd := []string{"pytest", "-q"}
	pyTools := PythonToolInputs{PythonVersion: "3.12", PytestVersion: "8.3"}

	pairs := []struct {
		name string
		a, b []string
	}{
		{"TERM", []string{"TERM=xterm"}, []string{"TERM=dumb"}},
		{"MY_FLAG", []string{"MY_FLAG=1"}, []string{"MY_FLAG=2"}},
	}
	for _, tc := range pairs {
		t.Run(tc.name, func(t *testing.T) {
			if FingerprintWithAllowlist(cands, "go1.24", tc.a, nil, false) == FingerprintWithAllowlist(cands, "go1.24", tc.b, nil, false) {
				t.Fatalf("Go full-env must mismatch on %s change", tc.name)
			}
			if NodeFingerprintWithAllowlist(nodeCmd, nodeTools, tc.a, nil, false) == NodeFingerprintWithAllowlist(nodeCmd, nodeTools, tc.b, nil, false) {
				t.Fatalf("Node full-env must mismatch on %s change", tc.name)
			}
			if PythonFingerprintWithAllowlist(pyCmd, pyTools, tc.a, nil, false) == PythonFingerprintWithAllowlist(pyCmd, pyTools, tc.b, nil, false) {
				t.Fatalf("Python full-env must mismatch on %s change", tc.name)
			}
		})
	}
}

func TestEnvPolicyV3DiffersFromV2(t *testing.T) {
	if GoEnvPolicyDomain != "dfs-cli-go-env-policy-v3" ||
		NodeEnvPolicyDomain != "dfs-cli-node-env-policy-v3" ||
		PythonEnvPolicyDomain != "dfs-cli-python-env-policy-v3" {
		t.Fatalf("unexpected v3 policy domains: %q %q %q", GoEnvPolicyDomain, NodeEnvPolicyDomain, PythonEnvPolicyDomain)
	}
	env := []string{"PATH=/bin", "MY_FLAG=1"}
	normEnv := NormalizeEnvWithMode(env, nil, false)

	goCands := []Candidate{{Argv: []string{"go", "test", "./..."}, Label: "default"}}
	goV2 := Fingerprint(goCands, []any{[]any{"dfs-cli-go-env-policy-v2", "full"}, "go1.24"}, normEnv)
	goV3 := FingerprintWithAllowlist(goCands, "go1.24", env, nil, false)
	if goV3 == goV2 {
		t.Fatal("Go v3 fingerprint must not collide with v2")
	}

	nodeCmd := []string{"npm", "test"}
	nodeTools := NodeToolInputs{Adapter: "vitest", NodeVersion: "v22", RunnerVersion: "3.0", PackageJSON: "pkg"}
	nodeV2Payload := struct {
		Schema       string      `json:"schema"`
		Policy       []any       `json:"policy"`
		OS           string      `json:"os"`
		Arch         string      `json:"arch"`
		Command      []string    `json:"command"`
		Adapter      string      `json:"adapter"`
		NodeVersion  string      `json:"node_version"`
		RunnerVer    string      `json:"runner_version"`
		PackageJSON  string      `json:"package_json"`
		LockfileName string      `json:"lockfile_name,omitempty"`
		LockfileHash string      `json:"lockfile_hash,omitempty"`
		ConfigBlobs  [][2]string `json:"config_blobs,omitempty"`
		Env          []string    `json:"env"`
	}{
		Schema:      "dfs-cli-node-env-policy-v2",
		Policy:      []any{"dfs-cli-node-env-policy-v2", "full"},
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		Command:     nodeCmd,
		Adapter:     nodeTools.Adapter,
		NodeVersion: nodeTools.NodeVersion,
		RunnerVer:   nodeTools.RunnerVersion,
		PackageJSON: nodeTools.PackageJSON,
		ConfigBlobs: [][2]string{},
		Env:         normEnv,
	}
	b, _ := json.Marshal(nodeV2Payload)
	sum := sha256.Sum256(b)
	nodeV2 := hex.EncodeToString(sum[:])
	if NodeFingerprintWithAllowlist(nodeCmd, nodeTools, env, nil, false) == nodeV2 {
		t.Fatal("Node v3 fingerprint must not collide with v2")
	}

	pyCmd := []string{"pytest", "-q"}
	pyTools := PythonToolInputs{PythonVersion: "3.12", PytestVersion: "8.3"}
	pyV2Payload := struct {
		Schema        string      `json:"schema"`
		Policy        []any       `json:"policy"`
		OS            string      `json:"os"`
		Arch          string      `json:"arch"`
		Command       []string    `json:"command"`
		PythonVersion string      `json:"python_version"`
		PytestVersion string      `json:"pytest_version"`
		LockfileName  string      `json:"lockfile_name,omitempty"`
		LockfileHash  string      `json:"lockfile_hash,omitempty"`
		ConfigBlobs   [][2]string `json:"config_blobs,omitempty"`
		Env           []string    `json:"env"`
	}{
		Schema:        "dfs-cli-python-env-policy-v2",
		Policy:        []any{"dfs-cli-python-env-policy-v2", "full"},
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		Command:       pyCmd,
		PythonVersion: pyTools.PythonVersion,
		PytestVersion: pyTools.PytestVersion,
		ConfigBlobs:   [][2]string{},
		Env:           normEnv,
	}
	pb, _ := json.Marshal(pyV2Payload)
	psum := sha256.Sum256(pb)
	pyV2 := hex.EncodeToString(psum[:])
	if PythonFingerprintWithAllowlist(pyCmd, pyTools, env, nil, false) == pyV2 {
		t.Fatal("Python v3 fingerprint must not collide with v2")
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
