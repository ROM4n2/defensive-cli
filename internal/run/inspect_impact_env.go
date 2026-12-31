package run

import (
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
)

const (
	maxInspectImpactEnvKeyLen  = 128
	maxInspectImpactEnvKeysOut = 50
)

func applyChangedEnvDiagnostics(report *inspectImpactJSONPayload, oldParts, curParts reuse.FingerprintParts) {
	changed, removed, ok := reuse.ChangedEnvKeyNames(oldParts, curParts)
	if !ok {
		return
	}
	out := make([]string, 0, min(len(changed), maxInspectImpactEnvKeysOut))
	for _, raw := range changed {
		if len(raw) > maxInspectImpactEnvKeyLen {
			continue
		}
		out = append(out, sanitizeImpactText(raw))
		if len(out) >= maxInspectImpactEnvKeysOut {
			break
		}
	}
	report.ChangedEnvKeys = out
	report.RemovedEnvKeysCount = removed
}
