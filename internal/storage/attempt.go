package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ROM4n2/defensive-cli/v5/internal/fsio"
)

// The lock serializes state transactions within one worktree. Its pathname is
// permanent: unlinking a locked file would allow another writer to lock a
// different inode. Closing the handle (including process death) releases it.
func LockReceipt(gitDir string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(gitDir, "dfs-state.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := tryLockReceipt(file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("cannot acquire receipt lock: %w", err)
	}
	return file, nil
}

// Attempt is a write-ahead intent. Its existence means a run may have produced
// contradictory evidence but not yet durably retired it. Only the owner of
// the receipt lock may create, recover or remove it.
type Attempt struct {
	Tree          string `json:"tree"`
	AcceptanceKey string `json:"acceptance_key,omitempty"`
	KeepProgress  bool   `json:"keep_progress,omitempty"`
}

const attemptName = "dfs-run-pending.json"

func attemptPath(gitDir string) string { return filepath.Join(gitDir, attemptName) }

func ReadAttempt(gitDir string) (Attempt, error) {
	body, err := os.ReadFile(attemptPath(gitDir))
	if err != nil {
		return Attempt{}, err
	}
	var attempt Attempt
	if err := json.Unmarshal(body, &attempt); err != nil {
		return Attempt{}, fmt.Errorf("invalid pending run: %w", err)
	}
	if attempt.Tree == "" {
		return Attempt{}, fmt.Errorf("pending run has no tree")
	}
	return attempt, nil
}

func SaveAttempt(gitDir string, attempt Attempt) error {
	data, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	return fsio.AtomicReplace(attemptPath(gitDir), data)
}

func ClearAttempt(gitDir string) error {
	err := os.Remove(attemptPath(gitDir))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// RequireSettled refuses even an unreadable or corrupt intent. Only a trusted
// run transaction may recover one; a gate must not repair receipt evidence.
func RequireSettled(gitDir string) error {
	_, err := ReadAttempt(gitDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("a previous run has unsettled receipt evidence")
}
