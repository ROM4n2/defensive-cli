package storage

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"github.com/ROM4n2/defensive-cli/go/internal/fsio"
)

const LastPassFileName = "dfs-run-last-pass.json"
const maxLastPassRecord = 4096

// LastPassRecord is the cached local full Go suite proof.
type LastPassRecord struct {
	Schema      int    `json:"schema"`
	Tree        string `json:"tree"`
	Fingerprint string `json:"fingerprint"`
	VerifiedAt  string `json:"verified_at"`
}

func LastPassPath(gitDir string) string {
	return filepath.Join(gitDir, LastPassFileName)
}

func LoadLastPass(path string) (LastPassRecord, bool) {
	file, err := os.Open(path)
	if err != nil {
		return LastPassRecord{}, false
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, maxLastPassRecord+1))
	if err != nil || len(body) > maxLastPassRecord {
		return LastPassRecord{}, false
	}
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return LastPassRecord{}, false
	}
	if _, ok := raw.(map[string]any); !ok {
		return LastPassRecord{}, false
	}
	var record LastPassRecord
	if err := json.Unmarshal(body, &record); err != nil {
		return LastPassRecord{}, false
	}
	return record, true
}

func SaveLastPass(path string, record LastPassRecord) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(record); err != nil {
		return err
	}
	return fsio.AtomicReplace(path, buffer.Bytes())
}

func DiscardLastPass(path string) bool {
	err := os.Remove(path)
	if err == nil || os.IsNotExist(err) {
		return true
	}
	return false
}
