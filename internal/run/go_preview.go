package run

import (
	"strings"

	"github.com/ROM4n2/defensive-cli/internal/engine"
)

// goPreview frames native JSON stdout events before passing their decoded
// Output fragments to the existing stateful secret redactor. The stderr
// stream is still ordinary text. Losing a JSON event may lose a private-key
// header, so suppress the rest of that stream instead of guessing.
const goPreviewEventLimit = 64 * 1024

type goPreview struct {
	pending  string
	last     string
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
		output, ok := engine.GoEventOutput(line)
		if !ok {
			p.withheld = true
			return withheld
		}
		if output != "" {
			p.last = redact(output)
		}
	}
	return p.last
}
