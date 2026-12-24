// Package receiptview owns the read-only `dfs-cli receipt` use case: it
// reads the stored receipt and the current worktree facts, classifies them
// through internal/receipt, and renders the result. It never executes
// tests, never refreshes timestamps, never issues a receipt and never
// writes any file.
package receiptview

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ROM4n2/defensive-cli/internal/config"
	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/receipt"
	"github.com/ROM4n2/defensive-cli/internal/storage"
)

type Options struct {
	ExplicitCwd string
	Markdown    bool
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

// worktreeID identifies the worktree without leaking its absolute path:
// the toplevel base name, plus the linked-worktree name when the git dir
// is not the plain ".git" directory.
func worktreeID(root, gitDir string) string {
	name := filepath.Base(root)
	if base := filepath.Base(gitDir); base != ".git" && base != "" {
		name += "/" + base
	}
	return name
}

// Show reads the receipt for the current worktree and renders it.
func Show(options Options) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	if root == "" {
		return blocked("receipt: cannot resolve the working directory.",
			"run `dfs-cli receipt` from inside a Git repository.")
	}
	if _, ok := git.Toplevel(root); !ok {
		return blocked("receipt: not inside a Git repository.",
			"run `dfs-cli receipt` from inside a Git repository.")
	}
	cfg, err := config.Load(root)
	if err != nil {
		var cfgErr *config.ConfigError
		if errors.As(err, &cfgErr) {
			return blocked("receipt: cannot load .dfs.toml — "+err.Error(),
				"fix .dfs.toml so it parses, then re-run `dfs-cli receipt`.")
		}
		return blocked("receipt: "+err.Error(),
			"fix .dfs.toml so it parses, then re-run `dfs-cli receipt`.")
	}
	gitDir, hasDir := git.Dir(root)
	if !hasDir {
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
	currentTree, treeKnown := git.WorktreeTreeHash(root)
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
	})
	text := view.RenderText()
	if options.Markdown {
		text = view.RenderMarkdown()
	}
	return Result{ExitCode: 0, Text: strings.TrimSuffix(text, "\n") + "\n"}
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
