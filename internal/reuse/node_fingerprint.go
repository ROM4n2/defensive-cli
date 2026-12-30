package reuse

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"runtime"
	"sort"
)

// NodeToolInputs captures all runtime, manifest, lockfile, and config blobs
// that determine Node (Vitest/Jest) test semantics.
type NodeToolInputs struct {
	Adapter       string            `json:"adapter"`
	NodeVersion   string            `json:"node_version"`
	RunnerVersion string            `json:"runner_version"`
	PackageJSON   string            `json:"package_json"`
	LockfileName  string            `json:"lockfile_name,omitempty"`
	LockfileHash  string            `json:"lockfile_hash,omitempty"`
	ConfigBlobs   map[string]string `json:"config_blobs,omitempty"`
}

// NodeFingerprintWithAllowlist computes the canonical Vitest/Jest cache
// fingerprint using NormalizeEnvWithMode. Omitted env_keys preserves 100% of
// the environment (aligned with #115 / ADR-0007); explicit allowlists retain
// mandatory Go/Node/locale/CI runtime keys (#103).
func NodeFingerprintWithAllowlist(command []string, tools NodeToolInputs, env, allowlist []string, allowlistSet bool) string {
	normEnv := NormalizeEnvWithMode(env, allowlist, allowlistSet)
	_, policy := policySpec(NodeEnvPolicyDomain, allowlist, allowlistSet)
	return nodeFingerprintFor(command, tools, normEnv, policy)
}

func nodeFingerprintFor(command []string, tools NodeToolInputs, normEnv []string, policy []any) string {
	configPairs := make([][2]string, 0, len(tools.ConfigBlobs))
	for k, v := range tools.ConfigBlobs {
		configPairs = append(configPairs, [2]string{k, v})
	}
	sort.Slice(configPairs, func(i, j int) bool {
		return configPairs[i][0] < configPairs[j][0]
	})
	payload := struct {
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
		Schema:       NodeEnvPolicyDomain,
		Policy:       policy,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		Command:      command,
		Adapter:      tools.Adapter,
		NodeVersion:  tools.NodeVersion,
		RunnerVer:    tools.RunnerVersion,
		PackageJSON:  tools.PackageJSON,
		LockfileName: tools.LockfileName,
		LockfileHash: tools.LockfileHash,
		ConfigBlobs:  configPairs,
		Env:          normEnv,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
