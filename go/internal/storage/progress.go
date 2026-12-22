package storage

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ROM4n2/defensive-cli/go/internal/fsio"
)

const ProgressFileName = "dfs-run-progress.json"

// ProgressRecord is the persisted scope and completion list for resumable shards.
type ProgressRecord struct {
	SchemaVersion string   `json:"schema_version"`
	TreeHash      string   `json:"tree_hash"`
	Command       []string `json:"command"`
	Completed     []string `json:"completed"`
}

func ProgressPath(gitDir string) string {
	return filepath.Join(gitDir, ProgressFileName)
}

func LoadProgress(path string) (ProgressRecord, bool) {
	body, err := os.ReadFile(path)
	if err != nil {
		return ProgressRecord{}, false
	}
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return ProgressRecord{}, false
	}
	if _, ok := raw.(map[string]any); !ok {
		return ProgressRecord{}, false
	}
	var record ProgressRecord
	if err := json.Unmarshal(body, &record); err != nil {
		return ProgressRecord{}, false
	}
	return record, true
}

func SaveProgress(path string, record ProgressRecord) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	completed := make([]string, 0, len(record.Completed))
	seen := make(map[string]bool, len(record.Completed))
	for _, id := range record.Completed {
		if !seen[id] {
			seen[id] = true
			completed = append(completed, id)
		}
	}
	command := record.Command
	if command == nil {
		command = []string{}
	}
	payload := ProgressRecord{
		SchemaVersion: record.SchemaVersion,
		TreeHash:      record.TreeHash,
		Command:       command,
		Completed:     completed,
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

func ClearProgress(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
