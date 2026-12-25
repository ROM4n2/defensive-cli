package reuse

import (
	"reflect"
	"testing"
)

func TestMandatoryPythonEnvKeysCannotBeExcluded(t *testing.T) {
	keys := []string{
		"PYTHONPATH",
		"PYTHONHASHSEED",
		"PYTHONHOME",
		"PYTHONOPT",
		"PYTHONUTF8",
		"PYTHONDONTWRITEBYTECODE",
		"PYTEST_ADDOPTS",
		"PYTEST_PLUGINS",
		"PYTEST_DISABLE_PLUGIN_AUTOLOAD",
		"VIRTUAL_ENV",
		"CONDA_PREFIX",
		"CONDA_DEFAULT_ENV",
		"UV_PROJECT_ENVIRONMENT",
		"TZ",
		"LC_ALL",
		"LANG",
	}
	for _, k := range keys {
		if !MandatoryEnvKey(k) {
			t.Fatalf("expected %s to be mandatory env key", k)
		}
	}
	env := []string{
		"PYTHONPATH=/tmp/src",
		"PYTEST_ADDOPTS=-x",
		"VIRTUAL_ENV=/venv",
		"CONDA_PREFIX=/conda",
		"UV_PROJECT_ENVIRONMENT=/uv",
		"CUSTOM_NOISE=1",
	}
	filtered := NormalizeEnvWithMode(env, nil, true)
	want := []string{
		"CONDA_PREFIX=/conda",
		"PYTEST_ADDOPTS=-x",
		"PYTHONPATH=/tmp/src",
		"UV_PROJECT_ENVIRONMENT=/uv",
		"VIRTUAL_ENV=/venv",
	}
	if !reflect.DeepEqual(filtered, want) {
		t.Fatalf("allowlist=[] filtered = %v, want %v", filtered, want)
	}
	full := NormalizeEnvWithMode(env, nil, false)
	if len(full) != len(env) {
		t.Fatalf("omitted env_keys must preserve 100%% of env: got %v", full)
	}
}

func TestPythonFingerprintWithAllowlistSensitivityAndDeterminism(t *testing.T) {
	base := PythonToolInputs{
		PythonVersion: "Python 3.12.7",
		PytestVersion: "pytest 8.3.3",
		LockfileName:  "uv.lock",
		LockfileHash:  "hash-lock-1",
		ConfigBlobs: map[string]string{
			"pyproject.toml": "blob-1",
			"pytest.ini":     "blob-2",
		},
	}
	cmd := []string{"pytest", "-q"}
	env := []string{"PYTHONPATH=src", "CUSTOM=a"}

	fp1 := PythonFingerprintWithAllowlist(cmd, base, env, nil, false)
	fp2 := PythonFingerprintWithAllowlist(cmd, base, env, nil, false)
	if fp1 == "" || fp1 != fp2 {
		t.Fatalf("expected deterministic non-empty fingerprint, got %q vs %q", fp1, fp2)
	}

	// Default mode hashes 100% of env (matches #115).
	fpEnv := PythonFingerprintWithAllowlist(cmd, base, []string{"PYTHONPATH=src", "CUSTOM=b"}, nil, false)
	if fp1 == fpEnv {
		t.Fatal("default full-env mode must react to any env change")
	}

	// Allowlist mode ignores non-mandatory CUSTOM, reacts to PYTHONPATH.
	fpAllowA := PythonFingerprintWithAllowlist(cmd, base, []string{"PYTHONPATH=src", "CUSTOM=a"}, nil, true)
	fpAllowB := PythonFingerprintWithAllowlist(cmd, base, []string{"PYTHONPATH=src", "CUSTOM=b"}, nil, true)
	if fpAllowA != fpAllowB {
		t.Fatalf("allowlist=[] should ignore non-mandatory CUSTOM: %q vs %q", fpAllowA, fpAllowB)
	}
	fpAllowPy := PythonFingerprintWithAllowlist(cmd, base, []string{"PYTHONPATH=other", "CUSTOM=a"}, nil, true)
	if fpAllowA == fpAllowPy {
		t.Fatal("allowlist=[] must still react to PYTHONPATH (#103)")
	}

	// Tool / lockfile / config blob changes invalidate fingerprint.
	pyVer := base
	pyVer.PythonVersion = "Python 3.13.0"
	if PythonFingerprintWithAllowlist(cmd, pyVer, env, nil, false) == fp1 {
		t.Fatal("python version change must change fingerprint")
	}
	ptVer := base
	ptVer.PytestVersion = "pytest 8.3.4"
	if PythonFingerprintWithAllowlist(cmd, ptVer, env, nil, false) == fp1 {
		t.Fatal("pytest version change must change fingerprint")
	}
	lock := base
	lock.LockfileHash = "hash-lock-2"
	if PythonFingerprintWithAllowlist(cmd, lock, env, nil, false) == fp1 {
		t.Fatal("lockfile hash change must change fingerprint")
	}
	cfg := base
	cfg.ConfigBlobs = map[string]string{"pyproject.toml": "blob-CHANGED", "pytest.ini": "blob-2"}
	if PythonFingerprintWithAllowlist(cmd, cfg, env, nil, false) == fp1 {
		t.Fatal("config blob change must change fingerprint")
	}
}
