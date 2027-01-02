// Package output owns agent-facing rendering: the two-line block contract, bounded
// engine tail and receipt success lines.
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
)

const TailLines = 40

func Block(w io.Writer, reason, action string) {
	fmt.Fprintf(w, "[BLOCK] %s\n[NEXT] %s\n", reason, action)
}

func BlockLine(w io.Writer, text string) {
	fmt.Fprintf(w, "[BLOCK] %s\n", text)
}

func NextLine(w io.Writer, text string) {
	fmt.Fprintf(w, "[NEXT] %s\n", text)
}

func PassLine(w io.Writer, text string) {
	fmt.Fprintf(w, "[PASS] %s\n", text)
}

func SkipLine(w io.Writer, text string) {
	fmt.Fprintf(w, "[SKIP] %s\n", text)
}

func NoticeLine(w io.Writer, text string) {
	fmt.Fprintf(w, "[NOTICE] %s\n", text)
}

func NoteLine(w io.Writer, text string) {
	fmt.Fprintf(w, "[NOTE] %s\n", text)
}

func OKLine(w io.Writer, text string) {
	fmt.Fprintf(w, "[OK] %s\n", text)
}

func DryLine(w io.Writer, text string) {
	fmt.Fprintf(w, "[DRY] %s\n", text)
}

func Raw(w io.Writer, text string) {
	fmt.Fprint(w, text)
}

func BaselineLine(w io.Writer, text string) {
	fmt.Fprintf(w, "[BASELINE] %s\n", text)
}

func Indented(w io.Writer, text string) {
	fmt.Fprintf(w, "  %s\n", text)
}

func FindingLine(w io.Writer, text string) {
	fmt.Fprintf(w, "  - %s\n", text)
}

func FailLine(w io.Writer, text string) {
	fmt.Fprintf(w, "[FAIL] %s\n", text)
}

func ShortHash(value string) string {
	if len(value) > 10 {
		return value[:10]
	}
	return value
}

func outputLines(text string) []string {
	trimmed := strings.TrimRightFunc(text, unicode.IsSpace)
	if trimmed == "" {
		return nil
	}
	normalized := strings.ReplaceAll(trimmed, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return strings.Split(normalized, "\n")
}

func printLines(w io.Writer, lines []string) {
	for _, line := range lines {
		fmt.Fprintln(w, line)
	}
}

func Tail(w io.Writer, text string) {
	printTail(w, outputLines(text))
}

func printTail(w io.Writer, lines []string) {
	if len(lines) > TailLines {
		fmt.Fprintf(w, "... (%d earlier line(s) omitted)\n", len(lines)-TailLines)
		lines = lines[len(lines)-TailLines:]
	}
	printLines(w, lines)
}

func Verified(w io.Writer, scope, treeHash string) {
	fmt.Fprintf(w, "verified: %s @ tree %s\n", scope, ShortHash(treeHash))
}

func VerifiedWithProvenance(w io.Writer, scope, treeHash, runner, source, baseline string, ran, reused int) {
	VerifiedWithSkipped(w, scope, treeHash, runner, source, baseline, ran, reused, 0)
}

func VerifiedWithSkipped(w io.Writer, scope, treeHash, runner, source, baseline string, ran, reused, skippedModules int) {
	if source == "" && runner == "" && skippedModules <= 0 {
		Verified(w, scope, treeHash)
		return
	}
	parts := make([]string, 0, 6)
	if runner != "" {
		parts = append(parts, "runner="+runner)
	}
	if source != "" {
		parts = append(parts, "source="+source)
	}
	if strings.HasPrefix(scope, "impact:") {
		if baseline != "" {
			parts = append(parts, "baseline="+ShortHash(baseline))
		}
		parts = append(parts, fmt.Sprintf("ran=%d", ran), fmt.Sprintf("reused=%d", reused))
	} else if reused > 0 {
		parts = append(parts, fmt.Sprintf("reused=%d", reused))
	}
	if skippedModules > 0 {
		parts = append(parts, fmt.Sprintf("skipped_modules=%d", skippedModules))
	}
	fmt.Fprintf(w, "verified: %s @ tree %s (%s)\n", scope, ShortHash(treeHash), strings.Join(parts, ", "))
}

func VerifiedRepository(w io.Writer, scope, treeHash string) {
	fmt.Fprintf(w, "verified (repository): %s @ tree %s\n", scope, ShortHash(treeHash))
}

func Targeted(w io.Writer, scope, treeHash string) {
	TargetedWithProof(w, scope, treeHash, 0)
}

func TargetedWithProof(w io.Writer, scope, treeHash string, proofSaved int) {
	suffix := ""
	if proofSaved == 1 {
		suffix = " (proof saved: 1 unit)"
	} else if proofSaved > 1 {
		suffix = fmt.Sprintf(" (proof saved: %d units)", proofSaved)
	}
	fmt.Fprintf(w, "targeted pass (no stop-gate receipt): %s @ tree %s%s\n", scope, ShortHash(treeHash), suffix)
	fmt.Fprintln(w, "[NEXT] run bare `dfs-cli run` (without a target path) before ending the turn to record the stop-gate receipt.")
}

func Reused(w io.Writer, scope, treeHash string) {
	fmt.Fprintf(w, "reused: %s @ tree %s (not rerun)\n", scope, ShortHash(treeHash))
}

func ReusedWithProvenance(w io.Writer, scope, treeHash, runner, source, baseline string, ran, reused int) {
	ReusedWithSkipped(w, scope, treeHash, runner, source, baseline, ran, reused, 0)
}

func ReusedWithSkipped(w io.Writer, scope, treeHash, runner, source, baseline string, ran, reused, skippedModules int) {
	if source == "" && runner == "" && skippedModules <= 0 {
		Reused(w, scope, treeHash)
		return
	}
	parts := []string{"not rerun"}
	if runner != "" {
		parts = append(parts, "runner="+runner)
	}
	if source != "" {
		parts = append(parts, "source="+source)
	}
	extra := strings.Join(parts, "; ")
	if strings.HasPrefix(scope, "impact:") {
		if baseline != "" {
			extra += ", baseline=" + ShortHash(baseline)
		}
		extra += fmt.Sprintf(", ran=%d, reused=%d", ran, reused)
	} else if reused > 0 {
		extra += fmt.Sprintf(", reused=%d", reused)
	}
	if skippedModules > 0 {
		extra += fmt.Sprintf(", skipped_modules=%d", skippedModules)
	}
	fmt.Fprintf(w, "reused: %s @ tree %s (%s)\n", scope, ShortHash(treeHash), extra)
}

func SkippedModulesNote(w io.Writer, summaries []string) {
	if len(summaries) == 0 {
		return
	}
	NoteLine(w, "skipped go module(s): "+strings.Join(summaries, ", "))
}

const maxShardSummaryItems = 5

func ShardSummary(ids []string) string {
	if len(ids) == 0 {
		return "none"
	}
	if len(ids) > maxShardSummaryItems {
		return strings.Join(ids[:maxShardSummaryItems], ", ") + fmt.Sprintf(" (+%d more)", len(ids)-maxShardSummaryItems)
	}
	return strings.Join(ids, ", ")
}

func ProgressResumeSkipped(w io.Writer, completed, total int, ids []string) {
	fmt.Fprintf(w, "[RUN] resume: skipping %d/%d completed shard(s): %s\n", completed, total, ShardSummary(ids))
}

func ProgressShardPassed(w io.Writer, id string, completed, total int) {
	fmt.Fprintf(w, "[RUN] shard passed: %s (%d/%d)\n", id, completed, total)
}

func ProgressShardsCompleted(w io.Writer, completed, total int, ids []string) {
	fmt.Fprintf(w, "[RUN] completed shards (%d/%d): %s\n", completed, total, ShardSummary(ids))
}

func ProgressShardsPending(w io.Writer, ids []string) {
	fmt.Fprintf(w, "[RUN] pending shards (%d): %s\n", len(ids), ShardSummary(ids))
}

type ResumeNotice struct {
	Executed     []string
	Total        int
	Saved        []string
	Recheck      []string
	SavedKnown   bool
	SaveError    string
	CleanupError string
	LoadError    string
}

// ResumeRecovery renders the post-block diagnostic explaining executed versus saved progress.
func ResumeRecovery(w io.Writer, notice ResumeNotice) {
	if notice.LoadError != "" {
		fmt.Fprintf(w, "[RUN] resume progress could not be read — %s\n", notice.LoadError)
	}
	if notice.SaveError != "" {
		fmt.Fprintf(w, "[RUN] resume progress save failed — %s\n", notice.SaveError)
	}
	if notice.CleanupError != "" {
		fmt.Fprintf(w, "[RUN] resume progress cleanup failed — %s\n", notice.CleanupError)
	}
	if notice.SavedKnown {
		if len(notice.Saved) != len(notice.Executed) || notice.SaveError != "" ||
			notice.CleanupError != "" || notice.Recheck != nil {
			fmt.Fprintf(w, "[RUN] resume: executed %d/%d shard(s): %s; saved %d shard(s): %s\n",
				len(notice.Executed), notice.Total, ShardSummary(notice.Executed),
				len(notice.Saved), ShardSummary(notice.Saved))
		}
		if notice.Recheck != nil {
			fmt.Fprintf(w, "[RUN] resume: recheck %d shard(s): %s\n", len(notice.Recheck), ShardSummary(notice.Recheck))
		}
		return
	}
	fmt.Fprintf(w, "[RUN] resume: executed %d/%d shard(s): %s; saved progress could not be confirmed\n",
		len(notice.Executed), notice.Total, ShardSummary(notice.Executed))
	if notice.Recheck != nil {
		fmt.Fprintf(w, "[RUN] resume: recheck all planned shard(s): %s\n", ShardSummary(notice.Recheck))
	}
}

func collapseProgress(text string, limit int) string {
	collapsed := strings.Join(strings.Fields(text), " ")
	runes := []rune(collapsed)
	if len(runes) > limit {
		collapsed = strings.TrimRightFunc(string(runes[:limit-3]), unicode.IsSpace) + "..."
	}
	return collapsed
}

func ProgressHeartbeat(w io.Writer, argv []string, elapsed, idle time.Duration, lastOutput string, hasOutput bool) {
	label := collapseProgress(strings.Join(argv, " "), 80)
	details := fmt.Sprintf("elapsed %.1fs", elapsed.Seconds())
	excerpt := collapseProgress(lastOutput, 80)
	if excerpt != "" {
		seconds := 0.0
		if hasOutput {
			seconds = idle.Seconds()
		}
		details += fmt.Sprintf(", last output %.1fs ago: \"%s\"", seconds, excerpt)
	} else {
		details += ", no output yet"
	}
	fmt.Fprintf(w, "[RUN] %s still running (%s)\n", label, details)
}

func JSONLine(w io.Writer, payload any) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(payload)
}

func JSONPretty(w io.Writer, payload any) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(payload)
}
