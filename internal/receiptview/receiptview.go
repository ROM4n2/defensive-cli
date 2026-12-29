// Package receiptview owns the read-only `dfs-cli receipt` use case: it
// reads the stored receipt and the current worktree facts, classifies them
// through internal/receipt, and renders the result. It never executes
// tests, never refreshes timestamps, never issues a receipt and never
// modifies a worktree, real index or receipt. The Git snapshot may write
// a temporary index and Git objects.
package receiptview

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/internal/config"
	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/receipt"
	"github.com/ROM4n2/defensive-cli/internal/storage"
)

const cliNoticeTTL = 7 * 24 * time.Hour

type Options struct {
	ExplicitCwd string
	Markdown    bool
	Version     string
	Now         func() time.Time
}

// Result is the rendered export. ExitCode is 0 when the export was
// rendered successfully — including when there is no evidence — because
// this command is a viewer, not a gate. Use `dfs-cli check --mode stop`
// to decide whether a turn may end.
type Result struct {
	ExitCode int
	Text     string
	Reason   string
	Action   string
}

func blocked(reason, action string) Result {
	return Result{ExitCode: 1, Reason: reason, Action: action}
}

func sameWorktreeSegment(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// worktreeID identifies the worktree without leaking its absolute path:
// the toplevel base name, plus the linked-worktree name when the git dir
// is not the plain ".git" directory and differs from the toplevel name.
func worktreeID(root, gitDir string) string {
	name := filepath.Base(root)
	if base := filepath.Base(gitDir); base != ".git" && base != "" && !sameWorktreeSegment(name, base) {
		name += "/" + base
	}
	return name
}

// Show reads the receipt for the current worktree and renders it.
func Show(options Options) Result {
	repo := git.ResolveRepoContext(options.ExplicitCwd)
	root := repo.Root
	if root == "" {
		return blocked("receipt: cannot resolve the working directory.",
			"run `dfs-cli receipt` from inside a Git repository.")
	}
	if !repo.InRepo {
		return blocked("receipt: not inside a Git repository.",
			"run `dfs-cli receipt` from inside a Git repository.")
	}
	cfg, err := config.Load(root)
	if err != nil {
		return blocked("receipt: cannot load .dfs.toml (details omitted from export).",
			"fix .dfs.toml so it parses, then re-run `dfs-cli receipt`.")
	}
	gitDir := repo.GitDir
	if gitDir == "" {
		return blocked("receipt: cannot resolve the git directory.",
			"run `dfs-cli receipt` from inside a Git repository.")
	}
	statePath := storage.StatePath(gitDir)
	record := storage.Record{}
	hasReceipt := false
	if _, statErr := os.Stat(statePath); statErr == nil {
		record = storage.Load(statePath)
		hasReceipt = record.TreeHash != ""
	}
	currentTree, treeKnown := git.WorktreeTreeHashForRoot(root)
	head, _ := git.HeadFullSHA(root)

	acceptanceMatches := false
	if record.AcceptanceKey != "" && len(cfg.AcceptanceCommand) > 0 {
		acceptanceMatches = receipt.AcceptanceKey(record.TreeHash, cfg.AcceptanceCommand) == record.AcceptanceKey
	}
	lastPass := storage.LastPassRecord{}
	hasLastPass := false
	if stored, loaded := storage.LoadLastPass(storage.LastPassPath(gitDir)); loaded {
		lastPass, hasLastPass = stored, true
	}
	var summary *receipt.ImpactSummary
	if record.ImpactSummary != nil {
		summary = &receipt.ImpactSummary{
			Ran:      record.ImpactSummary.Ran,
			Reused:   record.ImpactSummary.Reused,
			Total:    record.ImpactSummary.Total,
			Units:    record.ImpactSummary.Units,
			Triggers: record.ImpactSummary.Triggers,
		}
	}
	var cliEvents []receipt.CLIEventSummary
	if !options.Markdown {
		now := time.Now
		if options.Now != nil {
			now = options.Now
		}
		stored := filterActiveCLIEvents(storage.LoadCLIEvents(storage.CLIEventsPath(gitDir)), options.Version, now())
		if len(stored) > 0 {
			cliEvents = make([]receipt.CLIEventSummary, len(stored))
			for i, ev := range stored {
				cliEvents[i] = receipt.CLIEventSummary{
					Timestamp: ev.Timestamp,
					Kind:      ev.Kind,
					Command:   ev.Command,
					Version:   ev.Version,
					Detail:    ev.Detail,
				}
			}
		}
	}
	view := receipt.Describe(receipt.ViewInput{
		HasReceipt:           hasReceipt,
		TreeHash:             record.TreeHash,
		Target:               record.Target,
		VerifiedAt:           record.VerifiedAt,
		AcceptanceKey:        record.AcceptanceKey,
		CurrentTree:          currentTree,
		CurrentTreeKnown:     treeKnown,
		Worktree:             worktreeID(root, gitDir),
		Head:                 head,
		ConfigCommand:        cfg.TestCommand,
		AcceptanceCommand:    cfg.AcceptanceCommand,
		AcceptanceKeyMatches: acceptanceMatches,
		HasLastPass:          hasLastPass,
		LastPassTree:         lastPass.Tree,
		LastPassVerifiedAt:   lastPass.VerifiedAt,
		Source:               record.Source,
		Runner:               record.Runner,
		RecordedCommand:      record.Command,
		BaselineTree:         record.BaselineTree,
		ImpactSummary:        summary,
		CLIEvents:            cliEvents,
	})
	text := view.RenderText()
	if options.Markdown {
		text = view.RenderMarkdown()
	}
	return Result{ExitCode: 0, Text: strings.TrimSuffix(text, "\n") + "\n"}
}

func filterActiveCLIEvents(events []storage.CLIEvent, currentVersion string, now time.Time) []storage.CLIEvent {
	if len(events) == 0 {
		return nil
	}
	wantVer := strings.TrimSpace(currentVersion)
	out := make([]storage.CLIEvent, 0, len(events))
	for _, ev := range events {
		evVer := strings.TrimSpace(ev.Version)
		if wantVer != "" && evVer != "" && evVer != wantVer {
			continue
		}
		if tsRaw := strings.TrimSpace(ev.Timestamp); tsRaw != "" {
			ts, err := time.Parse(time.RFC3339Nano, tsRaw)
			if err != nil {
				ts, err = time.Parse(time.RFC3339, tsRaw)
			}
			if err == nil && now.Sub(ts) > cliNoticeTTL {
				continue
			}
		}
		out = append(out, ev)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// FormatFlag parses the --format value for the receipt command.
func FormatFlag(value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "text":
		return false, nil
	case "markdown", "md":
		return true, nil
	default:
		return false, fmt.Errorf("invalid choice: %s (choose from 'text', 'markdown')", value)
	}
}
