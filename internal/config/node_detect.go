package config

import (
	"encoding/json"
	"os"
	"strings"
)

// NodeRunnerInfo records single-source static detection facts for Node test runners.
type NodeRunnerInfo struct {
	Runner                string
	DisplayRunner         string
	ScriptMatched         bool
	CanonicalImpactScript bool
	Ambiguous             bool
	Command               []string
	PackageManager        string
	Capabilities          string
	Note                  string
}

// DetectNodeRunner inspects package.json and lockfiles inside root without
// executing scripts or following symlinks outside root.
func DetectNodeRunner(root string) NodeRunnerInfo {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return NodeRunnerInfo{}
	}
	defer dir.Close()
	if !markerPresent(dir, "package.json") {
		return NodeRunnerInfo{}
	}
	return detectNodeRunnerInRoot(dir)
}

func detectNodeRunnerInRoot(dir *os.Root) NodeRunnerInfo {
	info := NodeRunnerInfo{
		DisplayRunner: "unknown",
		Capabilities:  "runner-specific targeted tests",
		Note:          "test script is not an unambiguous supported full-run entry",
	}
	body, ok := readInspectManifest(dir, "package.json")
	var pkg struct {
		Scripts         map[string]string
		Dependencies    map[string]string
		DevDependencies map[string]string
		PackageManager  string
		Workspaces      json.RawMessage
	}
	if !ok || json.Unmarshal(body, &pkg) != nil {
		info.Ambiguous = true
		info.Note = "package.json could not be parsed safely"
		return info
	}
	if (len(pkg.Workspaces) != 0 && string(pkg.Workspaces) != "null") || markerPresent(dir, "pnpm-workspace.yaml") {
		info.Ambiguous = true
		info.Note = "workspace declarations require a reviewed whole-repository command"
		return info
	}
	declares := func(name string) bool {
		return pkg.Dependencies[name] != "" || pkg.DevDependencies[name] != ""
	}
	if declares("jest") && declares("vitest") {
		info.Ambiguous = true
		info.DisplayRunner = "Jest and Vitest (declared)"
		info.Note = "multiple test runners require manual review"
		return info
	}
	switch strings.TrimSpace(pkg.Scripts["test"]) {
	case "jest", "jest --ci":
		info.Runner = "jest"
		info.DisplayRunner = "Jest"
		info.ScriptMatched = true
		info.CanonicalImpactScript = true
		info.Capabilities = "--findRelatedTests (later adapter)"
	case "jest --runInBand":
		info.Runner = "jest"
		info.DisplayRunner = "Jest"
		info.ScriptMatched = true
		// Impact execution invokes Jest without --runInBand; do not drop it silently.
		info.CanonicalImpactScript = false
		info.Capabilities = "--findRelatedTests (later adapter)"
	case "vitest run", "vitest --run":
		info.Runner = "vitest"
		info.DisplayRunner = "Vitest"
		info.ScriptMatched = true
		info.CanonicalImpactScript = true
		info.Capabilities = "affected tests (later adapter)"
	case "node --test":
		info.Runner = "node --test"
		info.DisplayRunner = "node --test"
		info.ScriptMatched = true
	default:
		if declares("jest") {
			info.Runner = "jest"
			info.DisplayRunner = "Jest (declared)"
			info.Capabilities = "--findRelatedTests (later adapter)"
		} else if declares("vitest") {
			info.Runner = "vitest"
			info.DisplayRunner = "Vitest (declared)"
			info.Capabilities = "affected tests (later adapter)"
		}
	}
	if _, ok := pkg.Scripts["pretest"]; ok {
		info.Ambiguous = true
		info.Note = "pretest lifecycle script requires manual review"
		return info
	}
	if _, ok := pkg.Scripts["posttest"]; ok {
		info.Ambiguous = true
		info.Note = "posttest lifecycle script requires manual review"
		return info
	}
	if !info.ScriptMatched {
		return info
	}
	manager := strings.SplitN(pkg.PackageManager, "@", 2)[0]
	for _, pair := range [][2]string{
		{"package-lock.json", "npm"},
		{"npm-shrinkwrap.json", "npm"},
		{"pnpm-lock.yaml", "pnpm"},
		{"yarn.lock", "yarn"},
		{"bun.lock", "bun"},
		{"bun.lockb", "bun"},
	} {
		if markerPresent(dir, pair[0]) {
			if manager != "" && manager != pair[1] {
				info.Ambiguous = true
				info.Note = "package-manager declaration and lockfiles disagree"
				return info
			}
			manager = pair[1]
		}
	}
	info.PackageManager = manager
	switch manager {
	case "", "npm":
		info.Command = []string{"npm", "test", "--silent"}
	case "pnpm", "yarn":
		info.Command = []string{manager, "test"}
	default:
		info.Ambiguous = true
		info.Note = "unsupported package-manager declaration"
		return info
	}
	info.Note = ""
	return info
}
