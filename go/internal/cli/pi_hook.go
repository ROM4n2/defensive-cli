package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/ROM4n2/defensive-cli/go/internal/check"
	"github.com/ROM4n2/defensive-cli/go/internal/output"
)

const piHookSchema = "dfs-stop/1"

type piHookResponse struct {
	Schema   string `json:"schema"`
	Status   string `json:"status"`
	Basis    string `json:"basis,omitempty"`
	TreeHash string `json:"tree_hash,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Retry    *bool  `json:"retry,omitempty"`
}

func renderPiHook(stdout, stderr io.Writer, result check.Result) int {
	payload := piHookResponse{Schema: piHookSchema, Status: result.Status}
	switch result.Status {
	case check.StatusPass:
		if result.TreeHash != "" {
			payload.Basis = "receipt"
			payload.TreeHash = result.TreeHash
		} else {
			payload.Status = check.StatusUnavailable
			payload.Reason = "Stop gate returned pass without a tree hash; run `dfs-cli run` to verify."
		}
	case check.StatusClean:
	case check.StatusBlocked:
		payload.Reason = fmt.Sprintf("[BLOCK] %s\n[NEXT] %s", result.Reason, result.Action)
		retry := result.Retry
		payload.Retry = &retry
	default:
		payload.Status = check.StatusUnavailable
		payload.Reason = strings.TrimSpace(result.Reason + " " + result.Action)
		if payload.Reason == "" {
			payload.Reason = "Stop gate unavailable; fix the gate input and re-run `dfs-cli check --mode stop`."
		}
	}
	if err := output.JSONLine(stdout, payload); err != nil {
		output.Block(stderr,
			"failed to write Pi Stop JSON: "+err.Error(),
			"fix the hook output stream, then re-run `dfs-cli check --mode stop` manually.")
		return 1
	}
	return 0
}
