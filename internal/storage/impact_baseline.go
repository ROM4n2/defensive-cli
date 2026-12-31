package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/fsio"
)

const (
	ImpactBaselineFileName = "dfs-impact-baseline.json"
	ImpactBaselineSchema   = 1
	MaxCacheFileBytes      = 2 * 1024 * 1024
)

// BaselineGraphNode mirrors one normalized Go package node persisted in <git-dir>/.
type BaselineGraphNode struct {
	ImportPath     string   `json:"import_path"`
	Dir            string   `json:"dir"`
	ModuleDir      string   `json:"module_dir,omitempty"`
	HasTests       bool     `json:"has_tests,omitempty"`
	Imports        []string `json:"imports,omitempty"`
	TestImports    []string `json:"test_imports,omitempty"`
	XTestImports   []string `json:"xtest_imports,omitempty"`
	Deps           []string `json:"deps,omitempty"`
	CodeFiles      []string `json:"code_files,omitempty"`
	TestFiles      []string `json:"test_files,omitempty"`
	CgoFiles       []string `json:"cgo_files,omitempty"`
	IgnoredGoFiles []string `json:"ignored_go_files,omitempty"`
	InvalidGoFiles []string `json:"invalid_go_files,omitempty"`
	DirectTestExec bool     `json:"direct_test_exec,omitempty"`
}

// BaselinePythonNode mirrors one normalized Python module node persisted in <git-dir>/.
type BaselinePythonNode struct {
	Path           string   `json:"path"`
	Module         string   `json:"module"`
	IsPackage      bool     `json:"is_package,omitempty"`
	IsTest         bool     `json:"is_test,omitempty"`
	IsConftest     bool     `json:"is_conftest,omitempty"`
	Imports        []string `json:"imports,omitempty"`
	DynamicRisks   []string `json:"dynamic_risks,omitempty"`
	SubprocessRisk bool     `json:"subprocess_risk,omitempty"`
}

// BaselineFingerprintParts records leak-free component hashes alongside the
// full fingerprint so mismatch diagnostics never log env names or values.
type BaselineFingerprintParts struct {
	Policy            string            `json:"policy,omitempty"`              // "full" or "allowlist"
	PolicyHash        string            `json:"policy_hash,omitempty"`         // sha256 of policy domain + sorted allowlist keys
	CommandHash       string            `json:"command_hash,omitempty"`        // sha256 of command argv/labels
	ToolsHash         string            `json:"tools_hash,omitempty"`          // sha256 of OS/arch + toolchain/manifest/config blobs
	EnvHash           string            `json:"env_hash,omitempty"`            // sha256 of normalized env
	EnvCategoryHashes map[string]string `json:"env_category_hashes,omitempty"` // sha256 per fixed non-sensitive category
	EnvKeyDigests     map[string]string `json:"env_key_digests,omitempty"`     // sha256(key)->sha256(entry) prefixes; no raw names/values
}

// ImpactBaselineRecord persists the verified full-suite tree hash, fingerprint,
// and adapter-specific baseline snapshot strictly under <git-dir>/.
type ImpactBaselineRecord struct {
	Schema           int                           `json:"schema"`
	Adapter          string                        `json:"adapter,omitempty"`
	Tree             string                        `json:"tree"`
	Fingerprint      string                        `json:"fingerprint"`
	FingerprintParts *BaselineFingerprintParts     `json:"fingerprint_parts,omitempty"`
	VerifiedAt       string                        `json:"verified_at"`
	Nodes            map[string]BaselineGraphNode  `json:"nodes,omitempty"`
	PythonNodes      map[string]BaselinePythonNode `json:"python_nodes,omitempty"`
	TotalTestable    int                           `json:"total_testable,omitempty"`
	TestFiles        []string                      `json:"test_files,omitempty"`
}

func ImpactBaselinePath(gitDir string) string {
	return filepath.Join(gitDir, ImpactBaselineFileName)
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil, false
	}
	body, err := os.ReadFile(path)
	if err != nil || int64(len(body)) > maxBytes {
		return nil, false
	}
	return body, true
}

func writeBoundedAtomic(path string, payload any, maxBytes int64) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return err
	}
	if int64(buf.Len()) > maxBytes {
		return fmt.Errorf("%s exceeds %d byte cache limit (%d bytes)", filepath.Base(path), maxBytes, buf.Len())
	}
	return fsio.AtomicReplace(path, buf.Bytes())
}

func discardFile(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func LoadImpactBaseline(path string) (ImpactBaselineRecord, bool) {
	body, ok := readBoundedRegularFile(path, MaxCacheFileBytes)
	if !ok {
		return ImpactBaselineRecord{}, false
	}
	var record ImpactBaselineRecord
	if err := json.Unmarshal(body, &record); err != nil {
		return ImpactBaselineRecord{}, false
	}
	if record.Schema != ImpactBaselineSchema || record.Tree == "" {
		return ImpactBaselineRecord{}, false
	}
	switch record.Adapter {
	case "", "go":
		if len(record.Nodes) == 0 {
			return ImpactBaselineRecord{}, false
		}
	case "vitest", "jest":
		if record.TotalTestable <= 0 || len(record.TestFiles) == 0 || record.TotalTestable != len(record.TestFiles) {
			return ImpactBaselineRecord{}, false
		}
		for _, file := range record.TestFiles {
			if strings.TrimSpace(file) == "" {
				return ImpactBaselineRecord{}, false
			}
		}
	case "pytest":
		if len(record.PythonNodes) == 0 || record.TotalTestable <= 0 || len(record.TestFiles) == 0 || record.TotalTestable != len(record.TestFiles) {
			return ImpactBaselineRecord{}, false
		}
		for _, file := range record.TestFiles {
			if strings.TrimSpace(file) == "" {
				return ImpactBaselineRecord{}, false
			}
		}
		for key, node := range record.PythonNodes {
			if strings.TrimSpace(key) == "" || strings.TrimSpace(node.Path) == "" {
				return ImpactBaselineRecord{}, false
			}
		}
	default:
		return ImpactBaselineRecord{}, false
	}
	return record, true
}

func SaveImpactBaseline(path string, record ImpactBaselineRecord) error {
	if record.Schema == 0 {
		record.Schema = ImpactBaselineSchema
	}
	return writeBoundedAtomic(path, record, MaxCacheFileBytes)
}

func DiscardImpactBaseline(path string) error {
	return discardFile(path)
}
