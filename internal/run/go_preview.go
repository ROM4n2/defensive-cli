package run

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/ROM4n2/defensive-cli/v5/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
)

// goPreview frames native JSON stdout events before passing their decoded
// Output fragments to the existing stateful secret redactor. The stderr
// stream is still ordinary text. Losing a JSON event may lose a private-key
// header, so suppress the rest of that stream instead of guessing.
const (
	goPreviewEventLimit       = 64 * 1024
	goPreviewMaxActiveDisplay = 3
	goPreviewWithheldMsg      = "[NOTE] output withheld: incomplete or invalid Go event"
)

type goPreview struct {
	mu               sync.Mutex
	redactStatic     func(string) string
	pending          string
	last             string
	lastPkg          string
	running          map[string]bool
	finished         map[string]bool
	donePkgs         int
	failedPkgs       int
	hasFailure       bool
	firstFail        string
	firstFailEmitted bool
	withheld         bool
	withheldMsg      string
}

func (p *goPreview) sanitize(text string) string {
	if p.redactStatic != nil {
		return p.redactStatic(text)
	}
	safe, _ := leak.RedactSecrets(text, nil)
	return safe
}

func (p *goPreview) withheldText() string {
	if p.withheldMsg != "" {
		return p.withheldMsg
	}
	return goPreviewWithheldMsg
}

func (p *goPreview) markWithheld(msg string) {
	p.pending = ""
	p.running = nil
	p.firstFail = ""
	p.last = ""
	p.withheld = true
	if msg != "" {
		p.withheldMsg = msg
	} else {
		p.withheldMsg = goPreviewWithheldMsg
	}
}

func (p *goPreview) recordFinished(pkg string, failed bool) {
	delete(p.running, pkg)
	if p.finished == nil {
		p.finished = map[string]bool{}
	}
	if !p.finished[pkg] {
		p.finished[pkg] = true
		p.donePkgs++
		if failed {
			p.failedPkgs++
		}
	}
}

func (p *goPreview) setFirstFail(msg string) {
	p.hasFailure = true
	if p.firstFail == "" {
		p.firstFail = strings.Join(strings.Fields(p.sanitize(msg)), " ")
	}
}

func (p *goPreview) write(chunk string, redact func(string) string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.withheld {
		return p.withheldText()
	}
	for len(chunk) > 0 {
		index := strings.IndexByte(chunk, '\n')
		part := chunk
		if index >= 0 {
			part = chunk[:index]
		}
		if len(part) > goPreviewEventLimit-len(p.pending) {
			p.markWithheld(goPreviewWithheldMsg)
			return p.withheldText()
		}
		p.pending += part
		if index < 0 {
			break
		}
		line := strings.TrimSuffix(p.pending, "\r")
		p.pending = ""
		chunk = chunk[index+1:]
		if line == "" {
			continue
		}
		event, ok := engine.GoEventLifecycle(line)
		if !ok {
			p.markWithheld(goPreviewWithheldMsg)
			return p.withheldText()
		}
		if event.Action == "build-fail" {
			pkg := event.Package
			if pkg == "" {
				pkg = event.ImportPath
			}
			p.setFirstFail("FAIL build " + pkg)
			continue
		}
		if event.Test == "" && event.Package != "" {
			switch event.Action {
			case "start":
				if p.running == nil {
					p.running = map[string]bool{}
				}
				p.running[event.Package] = true
			case "pass", "skip":
				p.recordFinished(event.Package, false)
			case "fail":
				p.recordFinished(event.Package, true)
				p.setFirstFail("FAIL " + event.Package)
			}
		} else if event.Test != "" && event.Action == "fail" {
			p.setFirstFail(fmt.Sprintf("FAIL %s %s", event.Package, event.Test))
		}
		if event.Output != "" {
			next := redact(event.Output)
			if strings.HasPrefix(next, "[NOTE] output withheld:") {
				p.markWithheld(next)
				return p.withheldText()
			}
			trimmed := strings.TrimSpace(event.Output)
			if trimmed != "" || next != p.last {
				p.last = next
				p.lastPkg = event.Package
			}
			if strings.HasPrefix(trimmed, "--- FAIL:") {
				if strings.Contains(next, "FAIL") {
					p.setFirstFail(next)
				} else {
					p.setFirstFail(fmt.Sprintf("FAIL %s %s (%s)", event.Package, event.Test, next))
				}
			}
		}
	}
	if len(p.running) == 0 && p.donePkgs > 0 {
		return formatIdleBetweenPackages(p.donePkgs, p.failedPkgs, p.hasFailure)
	}
	if len(p.running) > 0 && (p.lastPkg == "" || !p.running[p.lastPkg]) {
		return formatActivePackages(p.running, p.donePkgs, p.failedPkgs, p.hasFailure)
	}
	return p.last
}

func (p *goPreview) snapshot() (HeartbeatSignal, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.withheld {
		return HeartbeatWithheld, p.withheldText()
	}
	if p.hasFailure && !p.firstFailEmitted && p.firstFail != "" {
		p.firstFailEmitted = true
		return HeartbeatFailure, p.firstFail
	}
	if len(p.running) > 0 {
		return HeartbeatRoutine, formatActivePackages(p.running, p.donePkgs, p.failedPkgs, p.hasFailure)
	}
	// Do NOT infer HeartbeatPostExit from len(running)==0 && donePkgs>0:
	// go test -json emits "start" lazily (e.g. sequential -p=1 or compiling next package).
	// True process exit is owned exclusively by process.Heartbeat.MainExited.
	if p.donePkgs > 0 {
		return HeartbeatRoutine, formatIdleBetweenPackages(p.donePkgs, p.failedPkgs, p.hasFailure)
	}
	return HeartbeatRoutine, p.last
}

func formatIdleBetweenPackages(done, failed int, hasFailure bool) string {
	if failed > 0 {
		return fmt.Sprintf("%d package(s) done (%d failed); building/waiting for next package or exit", done, failed)
	}
	if hasFailure {
		return fmt.Sprintf("%d package(s) done (failures seen); building/waiting for next package or exit", done)
	}
	return fmt.Sprintf("%d package(s) done; building/waiting for next package or exit", done)
}

func isGoMajorVersionSegment(seg string) bool {
	if len(seg) < 2 || seg[0] != 'v' || seg[1] == '0' {
		return false
	}
	n := 0
	for i := 1; i < len(seg); i++ {
		ch := seg[i]
		if ch < '0' || ch > '9' {
			return false
		}
		n = n*10 + int(ch-'0')
	}
	return n >= 2
}

func compactGoPkgName(pkg string) string {
	parts := strings.Split(pkg, "/")
	if len(parts) >= 4 && strings.Contains(parts[0], ".") {
		rest := parts[3:]
		if len(rest) >= 2 && isGoMajorVersionSegment(rest[0]) {
			rest = rest[1:]
		}
		return strings.Join(rest, "/")
	}
	if len(parts) == 3 {
		return strings.Join(parts[len(parts)-2:], "/")
	}
	return pkg
}

func formatActivePackages(running map[string]bool, done, failed int, hasFailure bool) string {
	names := make([]string, 0, len(running))
	for pkg := range running {
		names = append(names, compactGoPkgName(pkg))
	}
	sort.Strings(names)
	var list string
	if len(names) <= goPreviewMaxActiveDisplay {
		list = strings.Join(names, ", ")
	} else {
		list = fmt.Sprintf("%s (+%d more)", strings.Join(names[:goPreviewMaxActiveDisplay], ", "), len(names)-goPreviewMaxActiveDisplay)
	}
	if done == 0 && failed == 0 && !hasFailure {
		return "running: " + list
	}
	parts := make([]string, 0, 3)
	if done > 0 {
		parts = append(parts, fmt.Sprintf("%d done", done))
	}
	parts = append(parts, fmt.Sprintf("%d active", len(names)))
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	} else if hasFailure {
		parts = append(parts, "failures seen")
	}
	return fmt.Sprintf("running (%s): %s", strings.Join(parts, ", "), list)
}
