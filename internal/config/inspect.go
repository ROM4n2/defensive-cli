package config

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const inspectManifestLimit = 256 * 1024

// ProjectHint records static marker facts, never a verified test entry.
type ProjectHint struct {
	Engine       string
	Runner       string
	Command      []string
	Capabilities string
	Note         string
}

type Inspection struct {
	ExistingConfig bool
	Projects       []ProjectHint
}

// InspectRoot reads bounded manifests inside the repository without executing
// their contents. A malformed or inaccessible marker remains a candidate,
// but cannot supply a command.
func InspectRoot(root string) (Inspection, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return Inspection{}, err
	}
	defer dir.Close()
	var result Inspection
	result.ExistingConfig = markerPresent(dir, ConfigFileName)
	if markerPresent(dir, "go.mod") {
		hint := ProjectHint{Engine: "Go", Runner: "go test",
			Capabilities: "go list -deps -test -json; native test/build cache"}
		if body, ok := readInspectManifest(dir, "go.mod"); ok && hasGoModuleDirective(body) {
			hint.Command = DetectTestCommand(root)
		} else {
			hint.Note = "go.mod has no readable bounded module declaration"
		}
		result.Projects = append(result.Projects, hint)
	}
	for _, name := range []string{"pyproject.toml", "pytest.ini", "setup.cfg", "setup.py", "tox.ini"} {
		if markerPresent(dir, name) {
			result.Projects = append(result.Projects, inspectPython(dir))
			break
		}
	}
	if markerPresent(dir, "package.json") {
		result.Projects = append(result.Projects, inspectNode(dir))
	}
	return result, nil
}

// Only a module declaration is a static Go hint; do not claim to parse or
// validate the complete Go module grammar, which is the runner's responsibility.
func hasGoModuleDirective(body []byte) bool {
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" && fields[1] != "//" {
			return true
		}
	}
	return false
}

func markerPresent(dir *os.Root, name string) bool {
	_, err := dir.Lstat(name)
	return !errors.Is(err, fs.ErrNotExist)
}

func readInspectManifest(dir *os.Root, name string) ([]byte, bool) {
	info, err := dir.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > inspectManifestLimit {
		return nil, false
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, inspectManifestLimit+1))
	return body, err == nil && len(body) <= inspectManifestLimit
}

// HasLocalPytestCandidate checks the same candidates as the run default,
// without chasing paths outside the repository. Proposals use portable pytest.
func HasLocalPytestCandidate(root string) bool {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer dir.Close()
	for _, name := range pytestLocalExecutables {
		if info, err := dir.Stat(name); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func inspectPython(dir *os.Root) ProjectHint {
	hint := ProjectHint{Engine: "Python", Runner: "unknown",
		Capabilities: "pytest targeted runs; optional pytest-testmon/xdist",
		Note:         "no explicit pytest configuration or dependency"}
	pytest := false
	for _, name := range []string{"pytest.ini", "setup.cfg", "tox.ini"} {
		if !markerPresent(dir, name) {
			continue
		}
		body, ok := readInspectManifest(dir, name)
		if !ok {
			hint.Note = "Python configuration is not a readable bounded regular file"
			return hint
		}
		for _, line := range strings.Split(string(body), "\n") {
			marker := strings.TrimSpace(line)
			pytest = pytest || marker == "[pytest]" || marker == "[tool:pytest]"
		}
	}
	if markerPresent(dir, "pyproject.toml") {
		body, ok := readInspectManifest(dir, "pyproject.toml")
		var raw map[string]any
		if !ok || toml.Unmarshal(body, &raw) != nil {
			hint.Note = "pyproject.toml could not be parsed safely"
			return hint
		}
		tool := section(raw, "tool")
		_, configured := tool["pytest"].(map[string]any)
		pytest = pytest || configured || pythonDeclaresPytest(raw)
	}
	if pytest {
		hint.Runner = "pytest"
		hint.Command = []string{"pytest", "-q"}
		hint.Note = ""
	}
	return hint
}

func pythonDeclaresPytest(raw map[string]any) bool {
	project := section(raw, "project")
	lists := []any{project["dependencies"]}
	for _, groups := range []map[string]any{section(project, "optional-dependencies"), section(raw, "dependency-groups")} {
		for _, value := range groups {
			lists = append(lists, value)
		}
	}
	for _, list := range lists {
		values, _ := list.([]any)
		for _, value := range values {
			dep, _ := value.(string)
			name := strings.FieldsFunc(strings.ToLower(dep), func(c rune) bool {
				return strings.ContainsRune(" <>=!~;[@", c)
			})
			if len(name) != 0 && name[0] == "pytest" {
				return true
			}
		}
	}
	return false
}

// TestCommandTOML renders only the current, existing schema. It never
// generates fast_command, scopes, reuse, or a receipt.
func TestCommandTOML(command []string) (string, error) {
	body, err := toml.Marshal(map[string]any{"tests": map[string]any{"command": command}})
	return string(body), err
}

func inspectNode(dir *os.Root) ProjectHint {
	hint := ProjectHint{Engine: "Node", Runner: "unknown", Capabilities: "runner-specific targeted tests",
		Note: "test script is not an unambiguous supported full-run entry"}
	body, ok := readInspectManifest(dir, "package.json")
	var pkg struct {
		Scripts         map[string]string
		Dependencies    map[string]string
		DevDependencies map[string]string
		PackageManager  string
		Workspaces      json.RawMessage
	}
	if !ok || json.Unmarshal(body, &pkg) != nil {
		hint.Note = "package.json could not be parsed safely"
		return hint
	}
	if len(pkg.Workspaces) != 0 && string(pkg.Workspaces) != "null" {
		hint.Note = "workspace declarations require a reviewed whole-repository command"
		return hint
	}
	declares := func(name string) bool {
		return pkg.Dependencies[name] != "" || pkg.DevDependencies[name] != ""
	}
	if declares("jest") && declares("vitest") {
		hint.Runner = "Jest and Vitest (declared)"
		hint.Note = "multiple test runners require manual review"
		return hint
	}
	switch strings.TrimSpace(pkg.Scripts["test"]) {
	case "jest", "jest --ci", "jest --runInBand":
		hint.Runner, hint.Capabilities = "Jest", "--findRelatedTests (later adapter)"
	case "vitest run", "vitest --run":
		hint.Runner, hint.Capabilities = "Vitest", "affected tests (later adapter)"
	case "node --test":
		hint.Runner = "node --test"
	default:
		if declares("jest") {
			hint.Runner, hint.Capabilities = "Jest (declared)", "--findRelatedTests (later adapter)"
		} else if declares("vitest") {
			hint.Runner, hint.Capabilities = "Vitest (declared)", "affected tests (later adapter)"
		}
		return hint
	}
	if _, ok := pkg.Scripts["pretest"]; ok {
		hint.Note = "pretest lifecycle script requires manual review"
		return hint
	}
	if _, ok := pkg.Scripts["posttest"]; ok {
		hint.Note = "posttest lifecycle script requires manual review"
		return hint
	}
	manager := strings.SplitN(pkg.PackageManager, "@", 2)[0]
	for _, pair := range [][2]string{{"package-lock.json", "npm"}, {"npm-shrinkwrap.json", "npm"}, {"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lock", "bun"}, {"bun.lockb", "bun"}} {
		if markerPresent(dir, pair[0]) {
			if manager != "" && manager != pair[1] {
				hint.Note = "package-manager declaration and lockfiles disagree"
				return hint
			}
			manager = pair[1]
		}
	}
	switch manager {
	case "", "npm":
		hint.Command = []string{"npm", "test", "--silent"}
	case "pnpm", "yarn":
		hint.Command = []string{manager, "test"}
	default:
		hint.Note = "unsupported package-manager declaration"
		return hint
	}
	hint.Note = ""
	return hint
}
