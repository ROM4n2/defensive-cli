// Package receipt owns receipt issuance conditions, evidence matching and the
// acceptance key binding tree hash to effective argv. It performs no I/O.
package receipt

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

const (
	ProvenanceExecuted = "executed"
	ProvenanceReused   = "reused"
	ProvenanceMixed    = "mixed"
)

// ImpactSummary records bounded provenance details for an impact-selected receipt.
type ImpactSummary struct {
	Ran      int
	Reused   int
	Total    int
	Units    []string
	Triggers []string
}

// SkippedModule records one Go module excluded on the host platform.
type SkippedModule struct {
	Path   string
	Reason string
}

type Proof struct {
	TreeHash       string
	Target         string
	VerifiedAt     string
	FailCount      int
	AcceptanceKey  string
	Source         string
	Runner         string
	Command        []string
	BaselineTree   string
	ImpactSummary  *ImpactSummary
	SkippedModules []SkippedModule
}

// PassEvidence carries the required fields for issuing a verified receipt.
// Callers must supply non-empty Source, Runner, and Command.
type PassEvidence struct {
	TreeHash           string
	Target             string
	VerifiedAt         string
	AcceptedKey        string
	PreviousAcceptance string
	Source             string
	Runner             string
	Command            []string
	BaselineTree       string
	ImpactSummary      *ImpactSummary
	SkippedModules     []SkippedModule
}

// NewPassFromEvidence creates a passing Proof carrying required execution
// provenance and cloned slices/summaries.
func NewPassFromEvidence(ev PassEvidence) Proof {
	proof := NewPass(ev.TreeHash, ev.Target, ev.VerifiedAt, ev.AcceptedKey, ev.PreviousAcceptance)
	proof.Source = ev.Source
	proof.Runner = ev.Runner
	if len(ev.Command) > 0 {
		proof.Command = append([]string(nil), ev.Command...)
	}
	proof.BaselineTree = ev.BaselineTree
	proof.ImpactSummary = cloneImpactSummary(ev.ImpactSummary)
	if len(ev.SkippedModules) > 0 {
		proof.SkippedModules = append([]SkippedModule(nil), ev.SkippedModules...)
	}
	return proof
}

type VerdictKind int

const (
	VerdictZeroCases VerdictKind = iota
	VerdictTestFailure
	VerdictTreeChanged
	VerdictTargetedPass
	VerdictRecordPass
)

type Verdict struct {
	Kind        VerdictKind
	EmptyReason string
}

// Decide is the single owner of receipt issuance conditions: empty runs and failures
// never sign, a mid-run tree change never signs, targeted passes never sign.
func Decide(exitCode int, emptyReason string, targeted bool, treeBefore, treeAfter string) Verdict {
	if emptyReason != "" {
		return Verdict{Kind: VerdictZeroCases, EmptyReason: emptyReason}
	}
	if exitCode != 0 {
		return Verdict{Kind: VerdictTestFailure}
	}
	if treeBefore != treeAfter {
		return Verdict{Kind: VerdictTreeChanged}
	}
	if targeted {
		return Verdict{Kind: VerdictTargetedPass}
	}
	return Verdict{Kind: VerdictRecordPass}
}

// NewPass clears the failure counter and preserves an old acceptance key unless a new
// accepted key is supplied.
func NewPass(treeHash, target, verifiedAt, accepted, previousAcceptance string) Proof {
	key := accepted
	if key == "" {
		key = previousAcceptance
	}
	return Proof{TreeHash: treeHash, Target: target, VerifiedAt: verifiedAt, AcceptanceKey: key}
}

// NewPassWithProvenance creates a passing Proof carrying execution provenance
// and a cloned ImpactSummary when provided.
func NewPassWithProvenance(treeHash, target, verifiedAt, accepted, previousAcceptance, source, baselineTree string, summary *ImpactSummary) Proof {
	proof := NewPass(treeHash, target, verifiedAt, accepted, previousAcceptance)
	proof.Source = source
	proof.BaselineTree = baselineTree
	proof.ImpactSummary = cloneImpactSummary(summary)
	return proof
}

func cloneImpactSummary(summary *ImpactSummary) *ImpactSummary {
	if summary == nil {
		return nil
	}
	return &ImpactSummary{
		Ran:      summary.Ran,
		Reused:   summary.Reused,
		Total:    summary.Total,
		Units:    append([]string(nil), summary.Units...),
		Triggers: append([]string(nil), summary.Triggers...),
	}
}

func Matches(proof Proof, treeHash string) bool {
	return proof.TreeHash == treeHash
}

func AcceptanceKey(treeHash string, command []string) string {
	var body strings.Builder
	body.WriteByte('[')
	body.WriteString(pyJSONString(treeHash))
	body.WriteString(",[")
	for index, arg := range command {
		if index > 0 {
			body.WriteByte(',')
		}
		body.WriteString(pyJSONString(arg))
	}
	body.WriteString("]]")
	digest := sha256.Sum256([]byte(body.String()))
	return hex.EncodeToString(digest[:])
}

// pyJSONString matches Python json.dumps(..., ensure_ascii=True, separators=(",", ":")).
func pyJSONString(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, char := range value {
		switch char {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			switch {
			case char < 0x20:
				fmt.Fprintf(&out, `\u%04x`, char)
			case char <= 0x7e:
				out.WriteRune(char)
			case char <= 0xffff:
				fmt.Fprintf(&out, `\u%04x`, char)
			default:
				code := char - 0x10000
				high := 0xd800 + (code >> 10)
				low := 0xdc00 + (code & 0x3ff)
				fmt.Fprintf(&out, `\u%04x\u%04x`, high, low)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}
