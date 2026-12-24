package check

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/go/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/go/internal/git"
)

const (
	zeroSHA             = "0000000000000000000000000000000000000000"
	defaultStdinTimeout = 200 * time.Millisecond
	// EventStderrLine carries a preformatted line that belongs on stderr verbatim
	// (pre-push PASS lines and absolute progress lines, matching v4.5.0).
	EventStderrLine EventKind = 100
)

// PrePush runs the standalone `check --mode pre-push` anti-leak scan.
func PrePush(options Options) Result {
	return prePush(options, os.Stdin, time.Now)
}

func prePush(options Options, stdin *os.File, now func() time.Time) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	cfg, cfgEvents, ok := loadCheckConfig(root)
	if !ok {
		return resultWithEvents(1, cfgEvents)
	}
	extra, err := leak.CompileExtraPatterns(cfg.LeakExtraPatterns)
	if err != nil {
		return resultWithEvents(1, errorEvents(err.Error(), fixInputAction))
	}
	allowlist, err := loadLeakAllowlist(root)
	if err != nil {
		return resultWithEvents(1, errorEvents("leak allowlist unreadable: "+err.Error(), fixInputAction))
	}

	wrapFail := func(events []Event) Result {
		return resultWithEvents(1, append(events, pushWrapperEvents()...))
	}

	if !git.IsInsideWorkTree(root) {
		return wrapFail(errorEvents("leak(push): not a git repository: "+root, "run this inside a Git working tree."))
	}

	var shas []string
	if revRange := rangeValue(options); revRange != "" {
		shas, ok = git.RevList(root, revRange)
		if !ok {
			return wrapFail(errorEvents(
				"leak(push): invalid revision range: "+revRange,
				"pass a range Git can resolve, e.g. `origin/main..HEAD`.",
			))
		}
	} else {
		rawIn := readStdinNonblocking(stdin, defaultStdinTimeout)
		shas = commitsFromStdin(root, rawIn)
	}

	total := len(shas)
	if total == 0 {
		return resultWithEvents(0, []Event{{Kind: EventStderrLine, Text: "[PASS] leak-check (--push): 0 commits to scan."}})
	}

	t0 := now()
	hits := make([]leak.Finding, 0)
	if logOut, logOK := git.CommitMessagesBatch(root, shas); logOK {
		hits = append(hits, leak.ScanPushCommitMessages(logOut, allowlist, extra)...)
	}

	events := make([]Event, 0)
	for i, sha := range shas {
		elapsed := now().Sub(t0)
		if options.BudgetS > 0 && elapsed > time.Duration(options.BudgetS)*time.Second {
			return wrapFail(append(events,
				Event{Kind: EventBlock, Text: fmt.Sprintf(
					"leak(push): exceeded %ds scan budget at %d/%d commits; failing closed.", options.BudgetS, i, total,
				)},
				Event{Kind: EventNext, Text: fmt.Sprintf(
					"raise --budget-s and retry (scanned %d/%d commits).", i, total,
				)},
			))
		}
		if (i+1)%10 == 0 || i+1 == total {
			events = append(events, Event{Kind: EventStderrLine, Text: fmt.Sprintf("[leak] scanned %d/%d commit(s)", i+1, total)})
		}
		if diff, diffOK := git.CommitDiffZeroContext(root, sha); diffOK {
			hits = append(hits, leak.ScanPushCommitDiff(diff, sha, allowlist, extra, func(content string) bool {
				return git.ParentHasLiteralLine(root, sha, content)
			})...)
		}
	}

	if len(hits) > 0 {
		events = append(events, Event{Kind: EventBlock, Text: fmt.Sprintf("leak(push): %d finding(s) in pushed commits:", len(hits))})
		for _, finding := range hits[:min(len(hits), 100)] {
			events = append(events, Event{Kind: EventFinding, Text: finding.String()})
		}
		if len(hits) > 100 {
			events = append(events, Event{Kind: EventDetail, Text: fmt.Sprintf("... (%d total findings; showing first 100)", len(hits))})
		}
		events = append(events, Event{Kind: EventNext, Text: "rewrite the offending commit or rotate the leaked secret before pushing."})
		return wrapFail(events)
	}

	events = append(events, Event{Kind: EventStderrLine, Text: fmt.Sprintf("[PASS] leak(push): verified %d commit(s) cleanly.", total)})
	return resultWithEvents(0, events)
}

func rangeValue(options Options) string {
	if options.Range == nil {
		return ""
	}
	return *options.Range
}

func pushWrapperEvents() []Event {
	return errorEvents("pre-push leak scan failed (see findings above)", "clean the commits before pushing.")
}

func readStdinNonblocking(f *os.File, timeout time.Duration) string {
	if f == nil {
		return ""
	}
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	mode := info.Mode()
	if mode&os.ModeCharDevice != 0 {
		return ""
	}
	var raw []byte
	if mode.IsRegular() {
		raw, err = io.ReadAll(f)
		if err != nil && len(raw) == 0 {
			return ""
		}
	} else if mode&(os.ModeNamedPipe|os.ModeSocket) != 0 {
		raw = readPipeUntil(f.Fd(), timeout)
	} else {
		return ""
	}
	return strings.ToValidUTF8(string(raw), "�")
}

func commitsFromStdin(root, stdinText string) []string {
	shas := make([]string, 0)
	seen := make(map[string]bool)
	add := func(list []string) {
		for _, sha := range list {
			if sha != "" && !seen[sha] {
				seen[sha] = true
				shas = append(shas, sha)
			}
		}
	}
	for _, raw := range strings.Split(stdinText, "\n") {
		parts := strings.Fields(raw)
		if len(parts) < 4 {
			continue
		}
		localSHA, remoteSHA := parts[1], parts[3]
		if localSHA == zeroSHA {
			continue
		}
		var listed []string
		var ok bool
		if remoteSHA == zeroSHA {
			listed, ok = git.RevList(root, localSHA, "--not", "--remotes")
		} else {
			listed, ok = git.RevList(root, remoteSHA+".."+localSHA)
		}
		if ok {
			add(listed)
		}
	}
	return shas
}
