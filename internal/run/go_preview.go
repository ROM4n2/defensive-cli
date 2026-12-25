package run

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ROM4n2/defensive-cli/internal/engine"
)

// goPreview frames native JSON stdout events before passing their decoded
// Output fragments to the existing stateful secret redactor. The stderr
// stream is still ordinary text. Losing a JSON event may lose a private-key
// header, so suppress the rest of that stream instead of guessing.
const (
	goPreviewEventLimit       = 64 * 1024
	goPreviewMaxActiveDisplay = 3
)

type goPreview struct {
	pending  string
	last     string
	lastPkg  string
	running  map[string]bool
	withheld bool
}

func (p *goPreview) write(chunk string, redact func(string) string) string {
	const withheld = "[NOTE] output withheld: incomplete or invalid Go event"
	if p.withheld {
		return withheld
	}
	for len(chunk) > 0 {
		index := strings.IndexByte(chunk, '\n')
		part := chunk
		if index >= 0 {
			part = chunk[:index]
		}
		if len(part) > goPreviewEventLimit-len(p.pending) {
			p.pending = ""
			p.running = nil
			p.withheld = true
			return withheld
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
			p.running = nil
			p.withheld = true
			return withheld
		}
		if event.Test == "" && event.Package != "" {
			switch event.Action {
			case "start":
				if p.running == nil {
					p.running = map[string]bool{}
				}
				p.running[event.Package] = true
			case "pass", "fail", "skip":
				delete(p.running, event.Package)
			}
		}
		if event.Output != "" {
			next := redact(event.Output)
			if strings.TrimSpace(event.Output) != "" || next != p.last {
				p.last = next
				p.lastPkg = event.Package
			}
		}
	}
	if len(p.running) > 0 && (p.lastPkg == "" || !p.running[p.lastPkg]) {
		return formatActivePackages(p.running)
	}
	return p.last
}

func formatActivePackages(running map[string]bool) string {
	names := make([]string, 0, len(running))
	for pkg := range running {
		names = append(names, pkg)
	}
	sort.Strings(names)
	if len(names) <= goPreviewMaxActiveDisplay {
		return "running: " + strings.Join(names, ", ")
	}
	return fmt.Sprintf("running: %s (+%d more)", strings.Join(names[:goPreviewMaxActiveDisplay], ", "), len(names)-goPreviewMaxActiveDisplay)
}
