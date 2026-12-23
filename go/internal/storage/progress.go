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
// Evidence maps completed shard ids to the positive test count that proved them;
// legacy v1 records without evidence remain readable.
type ProgressRecord struct {
	SchemaVersion string         `json:"schema_version"`
	TreeHash      string         `json:"tree_hash"`
	Command       []string       `json:"command"`
	Completed     []string       `json:"completed"`
	Evidence      map[string]int `json:"evidence,omitempty"`
}

type progressWire struct {
	SchemaVersion string          `json:"schema_version"`
	TreeHash      string          `json:"tree_hash"`
	Command       []string        `json:"command"`
	Completed     []string        `json:"completed"`
	Evidence      json.RawMessage `json:"evidence"`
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
	var wire progressWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return ProgressRecord{}, false
	}
	record := ProgressRecord{
		SchemaVersion: wire.SchemaVersion,
		TreeHash:      wire.TreeHash,
		Command:       wire.Command,
		Completed:     wire.Completed,
	}
	if len(wire.Evidence) > 0 {
		record.Evidence = validEvidence(wire.Evidence, wire.Completed)
	}
	return record, true
}

// validEvidence keeps only positive counts for shards listed in completed.
// Missing, malformed or out-of-scope entries count as no evidence.
func validEvidence(raw json.RawMessage, completed []string) map[string]int {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}
	done := make(map[string]bool, len(completed))
	for _, id := range completed {
		done[id] = true
	}
	evidence := make(map[string]int)
	for id, value := range entries {
		if !done[id] {
			continue
		}
		var count int
		if err := json.Unmarshal(value, &count); err != nil || count <= 0 {
			continue
		}
		evidence[id] = count
	}
	if len(evidence) == 0 {
		return nil
	}
	return evidence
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
	evidence := make(map[string]int, len(record.Evidence))
	for id, count := range record.Evidence {
		if count > 0 && seen[id] {
			evidence[id] = count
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
	if len(evidence) > 0 {
		payload.Evidence = evidence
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
