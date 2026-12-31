package run

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

type progressStore interface {
	Load(path string) (storage.ProgressRecord, error)
	Save(path string, record storage.ProgressRecord) error
	Clear(path string) error
}

type diskProgressStore struct{}

func (diskProgressStore) Load(path string) (storage.ProgressRecord, error) {
	return storage.ReadProgress(path)
}

func (diskProgressStore) Save(path string, record storage.ProgressRecord) error {
	return storage.SaveProgress(path, record)
}

func (diskProgressStore) Clear(path string) error {
	return storage.ClearProgress(path)
}

// Recovery reports the executed, saved and recheck sets when resume progress degrades.
type Recovery struct {
	Executed     []string
	Saved        []string
	Recheck      []string
	Total        int
	SavedKnown   bool
	SaveError    string
	CleanupError string
	LoadError    string
}

type resumeProgress struct {
	store         progressStore
	path          string
	hasGitDir     bool
	treeHash      string
	command       []string
	shards        []string
	trusted       []string
	completed     []string
	evidence      map[string]int
	saved         []string
	savedEvidence map[string]int
	savedKnown    bool
	verified      bool
	saveErr       error
	loadErr       error
	clearErr      error
}

func cloneIDs(ids []string) []string {
	return append([]string(nil), ids...)
}

func cloneEvidence(evidence map[string]int) map[string]int {
	copied := make(map[string]int, len(evidence))
	for id, count := range evidence {
		copied[id] = count
	}
	return copied
}

func openResumeProgress(store progressStore, path string, hasGitDir bool, treeHash string, command, shards []string) (*resumeProgress, error) {
	if store == nil {
		store = diskProgressStore{}
	}
	progress := &resumeProgress{
		store: store, path: path, hasGitDir: hasGitDir, treeHash: treeHash,
		command: cloneIDs(command), shards: cloneIDs(shards), evidence: map[string]int{},
	}
	if !hasGitDir {
		progress.savedKnown = true
		return progress, nil
	}
	record, err := store.Load(path)
	if err != nil {
		if os.IsNotExist(err) {
			progress.savedKnown = true
		} else {
			progress.loadErr = err
			progress.savedKnown = false
		}
		return progress, nil
	}
	stored := reuse.Progress{
		SchemaVersion: record.SchemaVersion, TreeHash: record.TreeHash,
		Command: record.Command, Completed: record.Completed, Evidence: record.Evidence,
	}
	trusted, recheck, _, matched := reuse.SelectResume(stored, treeHash, command, shards)
	if !matched {
		progress.savedKnown = true
		return progress, nil
	}
	progress.trusted = cloneIDs(trusted)
	progress.completed = cloneIDs(trusted)
	for _, id := range trusted {
		progress.evidence[id] = stored.Evidence[id]
	}
	progress.saved = cloneIDs(trusted)
	progress.savedEvidence = cloneEvidence(progress.evidence)
	progress.savedKnown = true
	if len(recheck) > 0 {
		if err := progress.consumeLegacy(); err != nil {
			return nil, err
		}
	}
	return progress, nil
}

func (p *resumeProgress) consumeLegacy() error {
	if len(p.trusted) == 0 {
		if err := p.store.Clear(p.path); err != nil {
			return err
		}
		p.saved = nil
		p.savedEvidence = nil
		p.savedKnown = true
		return nil
	}
	record := storage.ProgressRecord{
		SchemaVersion: reuse.ProgressSchema(p.command), TreeHash: p.treeHash,
		Command: cloneIDs(p.command), Completed: cloneIDs(p.trusted), Evidence: cloneEvidence(p.evidence),
	}
	if err := p.store.Save(p.path, record); err != nil {
		return err
	}
	p.saved = cloneIDs(p.trusted)
	p.savedEvidence = cloneEvidence(p.evidence)
	p.savedKnown = true
	return nil
}

func (p *resumeProgress) trustedIDs() []string {
	return cloneIDs(p.trusted)
}

func (p *resumeProgress) completedIDs() []string {
	return cloneIDs(p.completed)
}

func (p *resumeProgress) completedCount() int {
	return len(p.completed)
}

func (p *resumeProgress) positiveEvidence() int {
	total := 0
	for _, count := range p.evidence {
		if count > 0 {
			total += count
		}
	}
	return total
}

func (p *resumeProgress) recordPassed(id string, count int) {
	p.completed = append(p.completed, id)
	p.evidence[id] = count
	if !p.hasGitDir {
		p.savedKnown = false
		return
	}
	record := storage.ProgressRecord{
		SchemaVersion: reuse.ProgressSchema(p.command), TreeHash: p.treeHash,
		Command: cloneIDs(p.command), Completed: cloneIDs(p.completed), Evidence: cloneEvidence(p.evidence),
	}
	if err := p.store.Save(p.path, record); err != nil {
		p.saveErr = err
		p.savedKnown = false
		return
	}
	p.saved = cloneIDs(p.completed)
	p.savedEvidence = cloneEvidence(p.evidence)
	p.savedKnown = true
	p.saveErr = nil
	p.loadErr = nil
}

func (p *resumeProgress) clear() {
	if !p.hasGitDir {
		p.savedKnown = false
		return
	}
	if err := p.store.Clear(p.path); err != nil {
		p.clearErr = err
		return
	}
	p.saved = nil
	p.savedEvidence = nil
	p.savedKnown = true
	p.verified = true
	p.clearErr = nil
	p.loadErr = nil
}

func (p *resumeProgress) degraded() bool {
	return p.saveErr != nil || p.loadErr != nil || p.clearErr != nil || !p.savedKnown
}

func (p *resumeProgress) verifySaved() {
	if p.verified || p.saveErr == nil || !p.hasGitDir {
		return
	}
	p.verified = true
	record, err := p.store.Load(p.path)
	if err != nil {
		p.saved = nil
		p.savedEvidence = nil
		p.savedKnown = os.IsNotExist(err)
		return
	}
	stored := reuse.Progress{
		SchemaVersion: record.SchemaVersion, TreeHash: record.TreeHash,
		Command: record.Command, Completed: record.Completed, Evidence: record.Evidence,
	}
	trusted, _, _, matched := reuse.SelectResume(stored, p.treeHash, p.command, p.shards)
	if !matched {
		p.saved = nil
		p.savedEvidence = nil
		p.savedKnown = false
		return
	}
	p.saved = cloneIDs(trusted)
	p.savedEvidence = make(map[string]int, len(trusted))
	for _, id := range trusted {
		p.savedEvidence[id] = stored.Evidence[id]
	}
	p.savedKnown = true
}

func (p *resumeProgress) recheckIDs() []string {
	if !p.savedKnown {
		return cloneIDs(p.shards)
	}
	savedSet := make(map[string]bool, len(p.saved))
	for _, id := range p.saved {
		savedSet[id] = true
	}
	recheck := make([]string, 0, len(p.shards)-len(p.saved))
	for _, id := range p.shards {
		if !savedSet[id] {
			recheck = append(recheck, id)
		}
	}
	return recheck
}

func (p *resumeProgress) recovery(showRecheck bool) *Recovery {
	p.verifySaved()
	if !p.degraded() {
		return nil
	}
	recovery := &Recovery{
		Executed: cloneIDs(p.completed), Total: len(p.shards), SavedKnown: p.savedKnown,
	}
	if p.savedKnown {
		recovery.Saved = cloneIDs(p.saved)
		if showRecheck {
			recovery.Recheck = p.recheckIDs()
		}
	} else if showRecheck {
		recovery.Recheck = cloneIDs(p.shards)
	}
	if p.loadErr != nil {
		recovery.LoadError = p.loadErr.Error()
	}
	if p.saveErr != nil {
		recovery.SaveError = p.saveErr.Error()
	}
	if p.clearErr != nil {
		recovery.CleanupError = p.clearErr.Error()
	}
	return recovery
}

func (p *resumeProgress) degradedReason() string {
	if p.saveErr != nil {
		return " Resume progress could not be saved — " + p.saveErr.Error() + "."
	}
	if p.loadErr != nil && !p.savedKnown {
		return " Resume progress could not be read — " + p.loadErr.Error() + "."
	}
	return ""
}

func (p *resumeProgress) timeoutAction(timeout time.Duration) string {
	p.verifySaved()
	suffix := "raise `[tests].run_timeout_s` or split large shards."
	if p.saveErr != nil {
		prefix := "fix the Git directory write error, then re-run `dfs-cli run`"
		if !p.savedKnown {
			return fmt.Sprintf("%s; saved progress could not be confirmed, so no shard can be safely resumed and all %d shard(s) must be rechecked; %s", prefix, len(p.shards), suffix)
		}
		if len(p.saved) == 0 {
			return fmt.Sprintf("%s; no saved progress is available, so all %d shard(s) must be rechecked; %s", prefix, len(p.shards), suffix)
		}
		return fmt.Sprintf("%s to resume the %d saved shard(s) and recheck the %d other shard(s); %s", prefix, len(p.saved), len(p.recheckIDs()), suffix)
	}
	if !p.savedKnown {
		return fmt.Sprintf("re-run `dfs-cli run`; saved progress could not be confirmed, so no shard can be safely resumed and all %d shard(s) must be rechecked; %s", len(p.shards), suffix)
	}
	if len(p.saved) == 0 {
		return fmt.Sprintf("re-run `dfs-cli run`; no saved progress is available, so all %d shard(s) must be rechecked; %s", len(p.shards), suffix)
	}
	return fmt.Sprintf("re-run `dfs-cli run` to resume the %d remaining shard(s); %s", len(p.recheckIDs()), suffix)
}

func (p *resumeProgress) failureAction() string {
	p.verifySaved()
	if !p.degraded() {
		return "fix the failure above, then re-run `dfs-cli run`."
	}
	if p.saveErr != nil {
		prefix := "fix the failure above and the Git directory write error, then re-run `dfs-cli run`"
		if !p.savedKnown {
			return prefix + "; saved progress could not be confirmed, so no passed shard can be safely resumed and passed shards must be rechecked."
		}
		if len(p.saved) == 0 {
			return prefix + "; no saved progress is available, so passed shards must be rechecked."
		}
		return fmt.Sprintf("%s; only %d saved shard(s) can be resumed and %d shard(s) must be rechecked.", prefix, len(p.saved), len(p.recheckIDs()))
	}
	if !p.savedKnown {
		return "fix the failure above, then re-run `dfs-cli run`; saved progress could not be confirmed, so no passed shard can be safely resumed and passed shards must be rechecked."
	}
	return "fix the failure above, then re-run `dfs-cli run`."
}

func (p *resumeProgress) cancelAction(base string) string {
	p.verifySaved()
	if p.saveErr == nil && p.loadErr == nil && p.savedKnown {
		return base
	}
	trimmed := strings.TrimSuffix(base, ".")
	if p.saveErr != nil {
		if !p.savedKnown {
			return trimmed + "; fix the Git directory write error, then re-run `dfs-cli run`; saved progress could not be confirmed, so no passed shard can be safely resumed."
		}
		if len(p.saved) == 0 {
			return trimmed + "; fix the Git directory write error, then re-run `dfs-cli run`; passed shards without saved progress will be rechecked."
		}
		return fmt.Sprintf("%s; fix the Git directory write error, then re-run `dfs-cli run`; only %d saved shard(s) can be resumed and %d shard(s) must be rechecked.",
			trimmed, len(p.saved), len(p.recheckIDs()))
	}
	if !p.savedKnown {
		return trimmed + "; saved progress could not be confirmed, so no passed shard can be safely resumed."
	}
	return base
}
