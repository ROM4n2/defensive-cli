// Package storage owns receipt encoding/decoding and atomic persistence. It never
// decides whether a receipt is valid; corrupted or missing reads as "never verified".
package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"github.com/ROM4n2/defensive-cli/v5/internal/fsio"
)

const StateFileName = "dfs-state.json"
const schemaVersion = "1"

// ImpactSummary persists bounded provenance details for impact-selected receipts.
type ImpactSummary struct {
	Ran      int      `json:"ran"`
	Reused   int      `json:"reused"`
	Total    int      `json:"total"`
	Units    []string `json:"units,omitempty"`
	Triggers []string `json:"triggers,omitempty"`
}

// SkippedModule persists one Go module excluded on the host platform.
type SkippedModule struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type Record struct {
	TreeHash       string
	Target         string
	VerifiedAt     string
	FailCount      int
	AcceptanceKey  string
	Source         string
	Runner         string
	Command        []string
	BaselineTree   string
	ImpactSummary  *ImpactSummary
	SkippedModules []SkippedModule
}

type wireRecord struct {
	SchemaVersion  string          `json:"schema_version"`
	TreeHash       string          `json:"tree_hash"`
	Target         string          `json:"target"`
	VerifiedAt     string          `json:"verified_at"`
	FailCount      int             `json:"fail_count"`
	AcceptanceKey  string          `json:"acceptance_key"`
	Source         string          `json:"source,omitempty"`
	Runner         string          `json:"runner,omitempty"`
	Command        []string        `json:"command,omitempty"`
	BaselineTree   string          `json:"baseline_tree,omitempty"`
	ImpactSummary  *ImpactSummary  `json:"impact_summary,omitempty"`
	SkippedModules []SkippedModule `json:"skipped_modules,omitempty"`
}

func StatePath(gitDir string) string {
	return filepath.Join(gitDir, StateFileName)
}

func Load(path string) Record {
	record, _ := ReadState(path)
	return record
}

// ReadState exposes I/O errors for receipt transactions. Historical malformed
// records still mean no evidence, exactly as they do for Load.
func ReadState(path string) (Record, error) {
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, err
	}
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return Record{}, nil
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return Record{}, nil
	}
	cmd, _ := optionalStringSlice(object["command"])
	return Record{
		TreeHash:      pyString(object["tree_hash"]),
		Target:        pyString(object["target"]),
		VerifiedAt:    pyString(object["verified_at"]),
		AcceptanceKey: pyString(object["acceptance_key"]),
		FailCount:     pyFailCount(object["fail_count"]),
		Source:        pyString(object["source"]),
		Runner:        pyString(object["runner"]),
		Command:       cmd,
		BaselineTree:   pyString(object["baseline_tree"]),
		ImpactSummary:  decodeImpactSummary(object["impact_summary"]),
		SkippedModules: decodeSkippedModules(object["skipped_modules"]),
	}, nil
}

func decodeSkippedModules(value any) []SkippedModule {
	items, ok := value.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	out := make([]SkippedModule, 0, len(items))
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return nil
		}
		modPath, ok := object["path"].(string)
		if !ok || modPath == "" {
			return nil
		}
		reason, ok := object["reason"].(string)
		if !ok {
			return nil
		}
		out = append(out, SkippedModule{Path: modPath, Reason: reason})
	}
	return out
}

func decodeImpactSummary(value any) *ImpactSummary {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	ran, ok := strictNonNegativeInt(object["ran"])
	if !ok {
		return nil
	}
	reused, ok := strictNonNegativeInt(object["reused"])
	if !ok {
		return nil
	}
	total, ok := strictNonNegativeInt(object["total"])
	if !ok {
		return nil
	}
	units, ok := optionalStringSlice(object["units"])
	if !ok {
		return nil
	}
	triggers, ok := optionalStringSlice(object["triggers"])
	if !ok {
		return nil
	}
	return &ImpactSummary{
		Ran:      ran,
		Reused:   reused,
		Total:    total,
		Units:    units,
		Triggers: triggers,
	}
}

func strictNonNegativeInt(value any) (int, bool) {
	number, ok := value.(float64)
	if !ok || number < 0 || number != math.Trunc(number) || number > math.MaxInt32 {
		return 0, false
	}
	return int(number), true
}

func optionalStringSlice(value any) ([]string, bool) {
	if value == nil {
		return nil, true
	}
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	if len(items) == 0 {
		return nil, true
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, text)
	}
	return out, true
}

// pyString mirrors Python's `str(value or "")` for historical receipt fields.
func pyString(value any) string {
	if value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return ""
	case float64:
		if typed == 0 {
			return ""
		}
		if typed == math.Trunc(typed) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return fmt.Sprint(typed)
	}
}

// pyFailCount mirrors `isinstance(fail_count, int) and fail_count >= 0` (bool is an int).
func pyFailCount(value any) int {
	switch typed := value.(type) {
	case float64:
		if typed >= 0 && typed == math.Trunc(typed) && typed <= math.MaxInt32 {
			return int(typed)
		}
	case bool:
		if typed {
			return 1
		}
		return 0
	}
	return 0
}

func Save(path string, record Record) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	payload := wireRecord{
		SchemaVersion: schemaVersion,
		TreeHash:      record.TreeHash,
		Target:        record.Target,
		VerifiedAt:    record.VerifiedAt,
		FailCount:     record.FailCount,
		AcceptanceKey: record.AcceptanceKey,
		Source:        record.Source,
		Runner:        record.Runner,
		Command:       record.Command,
		BaselineTree:   record.BaselineTree,
		ImpactSummary:  record.ImpactSummary,
		SkippedModules: record.SkippedModules,
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		return err
	}
	return fsio.AtomicReplace(path, buffer.Bytes())
}
