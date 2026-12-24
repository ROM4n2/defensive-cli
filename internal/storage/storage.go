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

	"github.com/ROM4n2/defensive-cli/internal/fsio"
)

const StateFileName = "dfs-state.json"
const schemaVersion = "1"

type Record struct {
	TreeHash      string
	Target        string
	VerifiedAt    string
	FailCount     int
	AcceptanceKey string
}

type wireRecord struct {
	SchemaVersion string `json:"schema_version"`
	TreeHash      string `json:"tree_hash"`
	Target        string `json:"target"`
	VerifiedAt    string `json:"verified_at"`
	FailCount     int    `json:"fail_count"`
	AcceptanceKey string `json:"acceptance_key"`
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
	return Record{
		TreeHash:      pyString(object["tree_hash"]),
		Target:        pyString(object["target"]),
		VerifiedAt:    pyString(object["verified_at"]),
		AcceptanceKey: pyString(object["acceptance_key"]),
		FailCount:     pyFailCount(object["fail_count"]),
	}, nil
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
