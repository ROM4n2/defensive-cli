package testplan

import (
	"fmt"
	"strings"
)

// BuildRequest is the value input for planning a single run invocation.
type BuildRequest struct {
	Root        string
	TestCommand []string
	FastCommand []string
	EngineName  string
	Target      *string
	Filter      string
	Base        string
	Changed     []Change
	FileExists  func(rel string) bool
	FlatCommand []string
}

func withFilterLabel(label, filter string) string {
	if filter == "" {
		return label
	}
	return fmt.Sprintf("%s (--filter %s)", label, filter)
}

// BuildPlan owns explicit/target/fast/derived/all scope selection.
func BuildPlan(req BuildRequest) (Plan, error) {
	if req.Target != nil {
		if req.EngineName == "go" {
			target, err := GoPlanTarget(req.Root, *req.Target, req.Base)
			if err != nil {
				return Plan{}, err
			}
			argv := WithGoDir(GoTestArgv(req.TestCommand, target.ModuleArg), target.ModuleDir, req.Root)
			return Plan{
				Argv:          argv,
				Label:         withFilterLabel(target.Label, req.Filter),
				RecordReceipt: req.Filter == "" && target.Label == "./...",
			}, nil
		}
		label, err := ValidateTarget(req.Root, *req.Target, req.Base)
		if err != nil {
			return Plan{}, err
		}
		argv := append(append([]string(nil), req.TestCommand...), label)
		return Plan{Argv: argv, Label: withFilterLabel(label, req.Filter), RecordReceipt: false}, nil
	}
	if req.Filter != "" {
		command := req.TestCommand
		if req.FlatCommand != nil {
			command = req.FlatCommand
		}
		return Plan{
			Argv:          append([]string(nil), command...),
			Label:         withFilterLabel("all", req.Filter),
			RecordReceipt: false,
		}, nil
	}
	if len(req.FastCommand) > 0 {
		return Plan{
			Argv:          append([]string(nil), req.FastCommand...),
			Label:         "fast",
			RecordReceipt: true,
		}, nil
	}
	command := req.TestCommand
	if req.FlatCommand != nil {
		command = req.FlatCommand
	}
	derived := []string(nil)
	if req.FlatCommand == nil {
		derived = ChangedTests(req.Changed, req.EngineName, req.FileExists)
	}
	if len(derived) > 0 {
		argv := append(append([]string(nil), command...), derived...)
		return Plan{
			Argv:          argv,
			Label:         strings.Join(derived, " "),
			RecordReceipt: true,
		}, nil
	}
	return Plan{
		Argv:          append([]string(nil), command...),
		Label:         "all",
		RecordReceipt: true,
	}, nil
}
