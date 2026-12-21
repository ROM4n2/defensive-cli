// Package receipt owns receipt issuance conditions, evidence matching and the
// acceptance key binding tree hash to effective argv. It performs no I/O.
package receipt

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

type Proof struct {
	TreeHash      string
	Target        string
	VerifiedAt    string
	FailCount     int
	AcceptanceKey string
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

func IncrementFailure(proof Proof) Proof {
	proof.FailCount++
	return proof
}

func ResetFailures(proof Proof) Proof {
	proof.FailCount = 0
	return proof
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
