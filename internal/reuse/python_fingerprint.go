package reuse

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"runtime"
	"sort"
)

// PythonToolInputs captures runtime, lockfile, and config blobs that govern
// pytest semantics.
type PythonToolInputs struct {
	PythonVersion string            `json:"python_version"`
	PytestVersion string            `json:"pytest_version"`
	LockfileName  string            `json:"lockfile_name,omitempty"`
	LockfileHash  string            `json:"lockfile_hash,omitempty"`
	ConfigBlobs   map[string]string `json:"config_blobs,omitempty"`
}

// PythonFingerprintWithAllowlist computes the canonical pytest cache
// fingerprint using NormalizeEnvWithMode. Omitted env_keys preserves 100% of
// the environment (aligned with #115 / ADR-0007); explicit allowlists retain
// mandatory Python/pytest/venv/locale/CI keys (#103).
func PythonFingerprintWithAllowlist(command []string, tools PythonToolInputs, env, allowlist []string, allowlistSet bool) string {
	normEnv := NormalizeEnvWithMode(env, allowlist, allowlistSet)
	_, policy := policySpec(PythonEnvPolicyDomain, allowlist, allowlistSet)
	return pythonFingerprintFor(command, tools, normEnv, policy)
}

func pythonFingerprintFor(command []string, tools PythonToolInputs, normEnv []string, policy []any) string {
	configPairs := make([][2]string, 0, len(tools.ConfigBlobs))
	for k, v := range tools.ConfigBlobs {
		configPairs = append(configPairs, [2]string{k, v})
	}
	sort.Slice(configPairs, func(i, j int) bool {
		return configPairs[i][0] < configPairs[j][0]
	})
	payload := struct {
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
		Schema:        PythonEnvPolicyDomain,
		Policy:        policy,
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		Command:       command,
		PythonVersion: tools.PythonVersion,
		PytestVersion: tools.PytestVersion,
		LockfileName:  tools.LockfileName,
		LockfileHash:  tools.LockfileHash,
		ConfigBlobs:   configPairs,
		Env:           normEnv,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
