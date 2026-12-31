// Package reuse owns resume/reuse eligibility, scope matching and invalidation
// decisions. It performs no I/O and never signs receipts.
package reuse

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
)

const (
	ProgressSchemaVersion = "1"
	LastPassSchema        = 1
)

// Candidate is one test invocation that would run for a full Go suite.
type Candidate struct {
	Argv  []string
	Label string
}

// Progress is the metadata stored in dfs-run-progress.json.
type Progress struct {
	SchemaVersion string
	TreeHash      string
	Command       []string
	Completed     []string
	Evidence      map[string]int
}

// LastPass is the metadata stored in dfs-run-last-pass.json.
type LastPass struct {
	Schema      int
	Tree        string
	Fingerprint string
	VerifiedAt  string
}

// ResumeEligible reports whether a run may use shard progress.
func ResumeEligible(resume, acceptance bool, target *string, engineName, label string, fastConfigured bool) bool {
	if !resume || acceptance || target != nil {
		return false
	}
	if engineName != "pytest" && engineName != "go" {
		return false
	}
	return !(fastConfigured && label == "fast")
}

// SelectShards returns completed shards (in shard order) and pending shards.
// Progress whose schema, tree or effective command differs is ignored.
// ProgressSchema selects the native evidence contract. Old Go package-level
// success counts cannot prove a test pass; Python evidence is unchanged.
func ProgressSchema(command []string) string {
	if engine.IsGoTest(command) {
		return "2"
	}
	return ProgressSchemaVersion
}

func SelectShards(progress Progress, treeHash string, command, shards []string) (completed, pending []string, matched bool) {
	pending = append([]string(nil), shards...)
	if progress.SchemaVersion != ProgressSchema(command) || progress.TreeHash != treeHash || !slices.Equal(progress.Command, command) {
		return nil, pending, false
	}
	doneSet := make(map[string]bool, len(progress.Completed))
	for _, id := range progress.Completed {
		doneSet[id] = true
	}
	completed = []string{}
	pending = pending[:0]
	for _, id := range shards {
		if doneSet[id] {
			completed = append(completed, id)
		} else {
			pending = append(pending, id)
		}
	}
	if len(completed) == 0 {
		completed = nil
	}
	return completed, pending, true
}

// SelectResume classifies completed shards as trusted (positive stored evidence)
// or legacy recheck candidates; the remaining shards stay pending.
func SelectResume(progress Progress, treeHash string, command, shards []string) (trusted, recheck, pending []string, matched bool) {
	completed, pending, matched := SelectShards(progress, treeHash, command, shards)
	if !matched {
		return nil, nil, pending, false
	}
	for _, id := range completed {
		if progress.Evidence[id] > 0 {
			trusted = append(trusted, id)
		} else {
			recheck = append(recheck, id)
		}
	}
	return trusted, recheck, pending, true
}

// LastPassTimestamp validates cached full-suite proof and returns its timestamp.
func LastPassTimestamp(candidate LastPass, treeHash, fingerprint string) (string, bool) {
	if candidate.Schema != LastPassSchema || candidate.Tree != treeHash || candidate.Fingerprint != fingerprint {
		return "", false
	}
	if len(candidate.VerifiedAt) == 0 || len(candidate.VerifiedAt) >= 64 {
		return "", false
	}
	if _, err := time.Parse(time.RFC3339Nano, candidate.VerifiedAt); err != nil {
		return "", false
	}
	return candidate.VerifiedAt, true
}

// FullGoCommand reports whether argv is an unselectored full Go suite command.
func FullGoCommand(argv []string) bool {
	if len(argv) == 3 {
		return argv[1] == "test" && argv[2] == "./..."
	}
	if len(argv) == 4 {
		return argv[1] == "test" && argv[2] == "-count=1" && argv[3] == "./..."
	}
	return false
}

// FreshGoCommand adds verbose output and disables the Go test cache for reuse runs.
func FreshGoCommand(argv []string) []string {
	if len(argv) == 0 {
		return nil
	}
	fresh := append([]string(nil), argv[:len(argv)-1]...)
	fresh = append(fresh, "-v")
	if !slices.Contains(argv, "-count=1") {
		fresh = append(fresh, "-count=1")
	}
	return append(fresh, argv[len(argv)-1])
}

// GoReuseEligible reports whether full Go suite reuse applies.
func GoReuseEligible(reuseFull, resume bool, engineName string, argv []string, hasRootGoMod bool) bool {
	return reuseFull && !resume && engineName == "go" && FullGoCommand(argv) && hasRootGoMod
}

// DisabledByCI reports whether the environment disables local full-suite reuse.
func DisabledByCI(env []string) bool {
	keys := []string{"CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"}
	for _, entry := range env {
		name, value, found := strings.Cut(entry, "=")
		if !found || value == "" {
			continue
		}
		if slices.Contains(keys, name) {
			return true
		}
	}
	return false
}

// Fingerprint hashes all inputs that can change the meaning of a full Go suite.
func Fingerprint(candidates []Candidate, tools any, env []string) string {
	sortedEnv := append([]string(nil), env...)
	sort.Strings(sortedEnv)
	pairs := make([]any, len(candidates))
	for index, candidate := range candidates {
		pairs[index] = []any{candidate.Argv, candidate.Label}
	}
	payload := []any{"dfs-cli-go-m4", runtime.GOOS, runtime.GOARCH, pairs, tools, sortedEnv}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
