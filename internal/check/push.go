package check

import (
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
)

const (
	defaultStdinTimeout = 200 * time.Millisecond
	// EventStderrLine carries a preformatted line that belongs on stderr verbatim
	// (pre-push PASS lines and absolute progress lines, matching v4.5.0).
	EventStderrLine EventKind = 100
)

// PrePush runs the standalone `check --mode pre-push` anti-leak scan.
func PrePush(options Options) Result {
	return prePush(options, os.Stdin, time.Now)
}

// pushGitReads is the required Git evidence boundary. The three reads can
// be failed independently in tests without changing a repository or PATH.
type pushGitReads struct {
	revList  func(string, ...string) ([]string, bool)
	messages func(string, []string) (string, bool)
	diff     func(string, string) (string, bool)
}

func prePush(options Options, stdin *os.File, now func() time.Time) Result {
	return prePushWithGit(options, stdin, now, pushGitReads{
		revList: git.RevList, messages: git.CommitMessagesBatch, diff: git.CommitDiffZeroContext,
	})
}

func prePushWithGit(options Options, stdin *os.File, now func() time.Time, reads pushGitReads) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	cfg, cfgEvents, ok, unknownKey := loadCheckConfig(root, options.Version)
	if !ok {
		return configFailureResult(cfgEvents, unknownKey)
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
		shas, ok = reads.revList(root, revRange)
		if !ok {
			return wrapFail(errorEvents(
				"leak(push): invalid revision range: "+revRange,
				"pass a range Git can resolve, e.g. `origin/main..HEAD`.",
			))
		}
	} else {
		rawIn, inputErr := readStdinNonblocking(stdin, defaultStdinTimeout)
		if inputErr != nil {
			return incompletePush(nil, "cannot read complete pre-push input: "+inputErr.Error())
		}
		shas, inputErr = commitsFromStdin(root, rawIn, reads.revList)
		if inputErr != nil {
			return incompletePush(nil, inputErr.Error())
		}
	}

	total := len(shas)
	if total == 0 {
		return resultWithEvents(0, []Event{{Kind: EventStderrLine, Text: "[PASS] leak-check (--push): 0 commits to scan."}})
	}

	t0 := now()
	logOut, logOK := reads.messages(root, shas)
	if !logOK {
		return incompletePush(nil, "git log failed while reading commit messages")
	}
	hits := leak.ScanPushCommitMessages(logOut, allowlist, extra)
	events := make([]Event, 0)
	budget := time.Duration(options.BudgetS) * time.Second
	for i, sha := range shas {
		if budget > 0 && now().Sub(t0) > budget {
			return wrapFail(append(events, pushBudgetEvents(options.BudgetS, i, total)...))
		}
		diff, diffOK := reads.diff(root, sha)
		if !diffOK {
			return incompletePush(events, fmt.Sprintf("git show failed while reading commit %d/%d", i+1, total))
		}
		hits = append(hits, leak.ScanPushCommitDiff(diff, sha, allowlist, extra, func(content string) bool {
			return git.ParentHasLiteralLine(root, sha, content)
		})...)
		if budget > 0 && now().Sub(t0) > budget {
			return wrapFail(append(events, pushBudgetEvents(options.BudgetS, i+1, total)...))
		}
		if (i+1)%10 == 0 || i+1 == total {
			events = append(events, Event{Kind: EventStderrLine, Text: fmt.Sprintf("[leak] scanned %d/%d commit(s)", i+1, total)})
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

// Incomplete scans never expose partial output or claim verification.
func incompletePush(events []Event, reason string) Result {
	return resultWithEvents(1, append(events, errorEvents(
		"leak(push): "+reason+"; scan incomplete.",
		"check Git and the pre-push input, then retry the push.",
	)...))
}

func pushBudgetEvents(seconds, scanned, total int) []Event {
	return errorEvents(
		fmt.Sprintf("leak(push): exceeded %ds scan budget at %d/%d commits; failing closed.", seconds, scanned, total),
		fmt.Sprintf("raise --budget-s and retry (scanned %d/%d commits).", scanned, total),
	)
}

func readStdinNonblocking(f *os.File, timeout time.Duration) (string, error) {
	if f == nil {
		return "", fmt.Errorf("stdin is unavailable")
	}
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("cannot stat stdin")
	}
	mode := info.Mode()
	if mode&os.ModeCharDevice != 0 {
		// Preserve standalone terminal/dev-null invocations without ref input.
		return "", nil
	}
	var raw []byte
	if mode.IsRegular() {
		raw, err = io.ReadAll(f)
	} else if mode&(os.ModeNamedPipe|os.ModeSocket) != 0 {
		raw, err = readPipeUntil(f.Fd(), timeout)
	} else {
		return "", fmt.Errorf("unsupported stdin type")
	}
	if err != nil {
		return "", fmt.Errorf("stdin read failed or did not reach EOF")
	}
	return strings.ToValidUTF8(string(raw), "�"), nil
}

// A ref update supplied by Git has two full object IDs of the same length.
// SHA-1 and SHA-256 are both supported; validate before revision parsing.
func validPushIDs(local, remote string) bool {
	if len(local) != len(remote) || (len(local) != 40 && len(local) != 64) {
		return false
	}
	_, localErr := hex.DecodeString(local)
	_, remoteErr := hex.DecodeString(remote)
	return localErr == nil && remoteErr == nil
}

func zeroPushID(id string) bool {
	return id == strings.Repeat("0", len(id))
}

func commitsFromStdin(root, stdinText string, revList func(string, ...string) ([]string, bool)) ([]string, error) {
	shas := make([]string, 0)
	seen := make(map[string]bool)
	for i, raw := range strings.Split(stdinText, "\n") {
		if strings.Trim(raw, " \t\r") == "" {
			continue
		}
		parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' })
		if len(parts) != 4 || !validPushIDs(parts[1], parts[3]) {
			return nil, fmt.Errorf("malformed pre-push input at line %d", i+1)
		}
		localSHA, remoteSHA := parts[1], parts[3]
		if zeroPushID(localSHA) {
			if zeroPushID(remoteSHA) {
				return nil, fmt.Errorf("malformed pre-push input at line %d", i+1)
			}
			continue
		}
		var listed []string
		var ok bool
		if zeroPushID(remoteSHA) {
			listed, ok = revList(root, localSHA, "--not", "--remotes")
		} else {
			listed, ok = revList(root, remoteSHA+".."+localSHA)
		}
		if !ok {
			return nil, fmt.Errorf("git rev-list failed for pre-push input at line %d", i+1)
		}
		for _, sha := range listed {
			if sha != "" && !seen[sha] {
				seen[sha] = true
				shas = append(shas, sha)
			}
		}
	}
	return shas, nil
}
