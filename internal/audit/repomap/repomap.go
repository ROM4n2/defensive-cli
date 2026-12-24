// Package repomap owns repo-map frontmatter and staleness decisions.
package repomap

import (
	"fmt"
	"regexp"
	"strings"
)

const RepoMapRel = ".dfs/repo-map.md"

var frontmatterRE = regexp.MustCompile(`(?s)\A---\n(.*?)\n---(?:\n|\z)`)

func ExtractGeneratedSHA(text string) string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	if text == "" {
		normalized = ""
	}
	match := frontmatterRE.FindStringSubmatch(normalized)
	if match == nil {
		return ""
	}
	fields := map[string]string{}
	for _, line := range strings.Split(match[1], "\n") {
		if !strings.Contains(line, ":") {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		value = strings.Trim(value, `"`)
		value = strings.Trim(value, `'`)
		fields[key] = value
	}
	return fields["generated_at_sha"]
}

type Input struct {
	Target       string
	InRepo       bool
	MapMissing   bool
	MapPath      string
	ReadError    string
	Text         string
	HeadSHA      string
	CommitExists bool
	RevListOK    bool
	RevListErr   string
	Distance     int
	MaxStale     int
}

type Outcome struct {
	ExitCode int
	Pass     string
	Reason   string
	Action   string
}

func short(value string) string {
	if len(value) > 10 {
		return value[:10]
	}
	return value
}

func block(reason, action string) Outcome {
	return Outcome{ExitCode: 1, Reason: reason, Action: action}
}

func Evaluate(input Input) Outcome {
	if !input.InRepo {
		return block(
			fmt.Sprintf("map-status: not a git repository: %s", input.Target),
			"run this from a Git working tree, or drop the repo-map check.",
		)
	}
	if input.MapMissing {
		return block(
			fmt.Sprintf("map-status: %s does not exist.", RepoMapRel),
			"regenerate the repo map (dfs-repo) or remove the map from CI.",
		)
	}
	if input.ReadError != "" {
		return block(
			fmt.Sprintf("map-status: cannot read %s: %s", input.MapPath, input.ReadError),
			"fix the file permissions and re-run `dfs-cli check --mode ci`.",
		)
	}
	genSHA := ExtractGeneratedSHA(input.Text)
	if genSHA == "" {
		return block(
			fmt.Sprintf("map-status: %s lacks 'generated_at_sha' frontmatter.", RepoMapRel),
			"regenerate the repo map so its frontmatter carries the commit sha.",
		)
	}
	if input.HeadSHA == "" {
		return block(
			"map-status: repository has no commits (HEAD unresolvable).",
			"commit at least once, then regenerate the repo map.",
		)
	}
	if !input.CommitExists {
		return block(
			fmt.Sprintf("map-status: generated_at_sha '%s' is not a commit in this repository.", genSHA),
			"regenerate the repo map on this branch.",
		)
	}
	if !input.RevListOK {
		return block(
			fmt.Sprintf("map-status: git rev-list failed: %s", input.RevListErr),
			"verify the repository is not shallow/partial, then re-run the gate.",
		)
	}
	if input.Distance > input.MaxStale {
		return block(
			fmt.Sprintf(
				"map-status: %s is %d commit(s) behind HEAD (limit=%d, generated_at_sha=%s, head=%s).",
				RepoMapRel, input.Distance, input.MaxStale, short(genSHA), short(input.HeadSHA),
			),
			"regenerate .dfs/repo-map.md so it reflects current HEAD.",
		)
	}
	return Outcome{
		ExitCode: 0,
		Pass: fmt.Sprintf(
			"map-status: %s is %d commit(s) behind HEAD (limit=%d, generated_at_sha=%s).",
			RepoMapRel, input.Distance, input.MaxStale, short(genSHA),
		),
	}
}
