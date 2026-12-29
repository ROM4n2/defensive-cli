package reuse

import (
	"sort"
	"strings"
)

const (
	EnvCatToolchain     = "toolchain"
	EnvCatLocale        = "locale"
	EnvCatCI            = "ci"
	EnvCatOSSystem      = "os_system"
	EnvCatShellTerminal = "shell_terminal"
	EnvCatAgentHarness  = "agent_harness"
	EnvCatOther         = "other"
)

// sortedEnvCategories lists the 7 fixed public non-sensitive categories in
// deterministic alphabetical order.
var sortedEnvCategories = []string{
	EnvCatAgentHarness,
	EnvCatCI,
	EnvCatLocale,
	EnvCatOSSystem,
	EnvCatOther,
	EnvCatShellTerminal,
	EnvCatToolchain,
}

func hasAnyPrefix(upper string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(upper, p) {
			return true
		}
	}
	return false
}

// ClassifyEnvCategory maps an env variable key into one of the 7 fixed public
// non-sensitive diagnostic categories. Raw keys and values are never stored.
func ClassifyEnvCategory(key string) string {
	if strings.HasPrefix(key, "=") {
		return EnvCatOSSystem
	}
	upper := strings.ToUpper(key)
	if isCIEnvKey(upper) {
		return EnvCatCI
	}
	if isAgentHarnessEnvKey(upper) {
		return EnvCatAgentHarness
	}
	if isLocaleEnvKey(upper) {
		return EnvCatLocale
	}
	if isToolchainEnvKey(upper) {
		return EnvCatToolchain
	}
	if isShellTerminalEnvKey(upper) {
		return EnvCatShellTerminal
	}
	if isOSSystemEnvKey(upper) {
		return EnvCatOSSystem
	}
	return EnvCatOther
}

func isCIEnvKey(upper string) bool {
	switch upper {
	case "CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID",
		"BUILD_NUMBER", "BUILD_ID", "JENKINS_URL", "TRAVIS", "CIRCLECI",
		"GITLAB_CI", "BUILDKITE", "TEAMCITY_VERSION", "APPVEYOR",
		"AZURE_PIPELINES", "CODEBUILD_BUILD_ID", "DRONE",
		"BITBUCKET_BUILD_NUMBER", "RUNNER_OS", "RUNNER_ARCH",
		"RUNNER_TEMP", "RUNNER_TOOL_CACHE":
		return true
	}
	return hasAnyPrefix(upper, []string{
		"GITHUB_", "GITLAB_", "CI_", "BUILDKITE_", "CIRCLE_",
		"TRAVIS_", "AZURE_", "ACTIONS_", "BUILD_",
	})
}

func isAgentHarnessEnvKey(upper string) bool {
	switch upper {
	case "CLAUDECODE", "AI_AGENT":
		return true
	}
	return hasAnyPrefix(upper, []string{
		"ANTIGRAVITY_", "AGY_", "CLAUDE_", "CODEX_", "CURSOR_",
		"WINDSURF_", "COPILOT_", "AIDER_", "CODEIUM_", "OPENCODE_",
		"ROO_", "CLINE_", "DEVIN_", "JUNIE_", "AGENT_", "MCP_",
		"VSCODE_", "PI_CODING_AGENT_", "PI_AGENT_",
	})
}

func isLocaleEnvKey(upper string) bool {
	switch upper {
	case "TZ", "TZDIR", "LANG", "LANGUAGE", "CHARSET",
		"ICU_TIMEZONE_FILES_DIR", "LOCALE":
		return true
	}
	return strings.HasPrefix(upper, "LC_")
}

func isToolchainEnvKey(upper string) bool {
	if MandatoryEnvKey(upper) {
		return true
	}
	switch upper {
	case "PATH", "PATHEXT", "CC", "CXX", "LD", "AR", "RANLIB", "MAKE",
		"CFLAGS", "CXXFLAGS", "LDFLAGS", "CPATH", "C_INCLUDE_PATH",
		"CPLUS_INCLUDE_PATH", "LIBRARY_PATH", "LD_LIBRARY_PATH",
		"DYLD_LIBRARY_PATH", "DYLD_FALLBACK_LIBRARY_PATH",
		"TOOLCHAIN", "COMPILER":
		return true
	}
	return hasAnyPrefix(upper, []string{
		"GO", "CGO", "PYTHON", "PYTEST_", "CONDA_", "UV_", "PIP_", "POETRY_",
		"NODE_", "NPM_", "PNPM_", "YARN_", "NVM_", "VOLTA_", "FNM_",
		"DENO_", "BUN_", "CARGO_", "RUSTUP_", "JAVA_", "JDK_", "GRADLE_",
		"MAVEN_", "M2_", "DOTNET_", "NUGET_", "PKG_CONFIG_", "CMAKE_",
		"CC_", "CXX_", "LD_", "AR_", "MAKE_",
	})
}

func isShellTerminalEnvKey(upper string) bool {
	switch upper {
	case "SHELL", "TERM", "TERMCAP", "TERMINFO", "TERMINFO_DIRS",
		"TERM_PROGRAM", "TERM_PROGRAM_VERSION", "COLORTERM",
		"CLICOLOR", "CLICOLOR_FORCE", "FORCE_COLOR", "NO_COLOR",
		"WT_SESSION", "WT_PROFILE_ID", "TMUX", "TMUX_PANE", "STY",
		"SHLVL", "PWD", "OLDPWD", "PS1", "PS2", "PS3", "PS4",
		"PROMPT", "PROMPT_COMMAND", "COLUMNS", "LINES",
		"PAGER", "MANPAGER", "EDITOR", "VISUAL", "LS_COLORS", "LSCOLORS",
		"CYGWIN", "WSLENV", "EXEPATH", "PLINK_PROTOCOL", "_",
		"HISTFILE", "HISTSIZE", "CONEMU", "ANSICON":
		return true
	}
	return hasAnyPrefix(upper, []string{
		"WT_", "TERM_", "TMUX_", "CONEMU", "ANSICON", "STARSHIP_",
		"ITERM_", "KITTY_", "ALACRITTY_", "WARP_", "MSYS", "MINGW_",
		"WSL_", "GIT_BASH", "POWERSHELL_", "BASH_", "ZSH_", "FISH_",
		"OH_MY_ZSH",
	})
}

func isOSSystemEnvKey(upper string) bool {
	switch upper {
	case "HOME", "USER", "LOGNAME", "USERNAME", "USERPROFILE",
		"HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA",
		"PROGRAMDATA", "PROGRAMW6432", "SYSTEMROOT", "SYSTEMDRIVE",
		"WINDIR", "OS", "COMSPEC", "NUMBER_OF_PROCESSORS",
		"COMPUTERNAME", "HOSTNAME", "HOSTTYPE", "MACHTYPE", "OSTYPE",
		"TMP", "TEMP", "TMPDIR", "PUBLIC", "ALLUSERSPROFILE",
		"USERDOMAIN", "USERDOMAIN_ROAMINGPROFILE", "LOGONSERVER",
		"SESSIONNAME", "DRIVERDATA", "ONEDRIVE", "ONEDRIVECOMMERCIAL",
		"ONEDRIVECONSUMER", "DISPLAY", "WAYLAND_DISPLAY",
		"DBUS_SESSION_BUS_ADDRESS", "PSMODULEPATH":
		return true
	}
	return hasAnyPrefix(upper, []string{
		"XDG_", "WINDOWS", "SYSTEM", "PROGRAMFILES", "COMMONPROGRAMFILES",
		"PROCESSOR_",
	})
}

// ComputeEnvCategoryHashes partitions normalized env entries into the 7 fixed
// non-sensitive categories and returns the sha256 hash of each non-empty
// category's sorted entries. Empty categories are omitted so adding or removing
// the sole entry of a category changes the map entry cleanly.
func ComputeEnvCategoryHashes(normEnv []string) map[string]string {
	if len(normEnv) == 0 {
		return nil
	}
	buckets := make(map[string][]string, len(sortedEnvCategories))
	for _, entry := range normEnv {
		cat := ClassifyEnvCategory(envEntryKey(entry))
		buckets[cat] = append(buckets[cat], entry)
	}
	out := make(map[string]string, len(buckets))
	for cat, entries := range buckets {
		sort.Strings(entries)
		if h := hashJSON(entries); h != "" {
			out[cat] = h
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// changedEnvCategories returns sorted category names whose hashes differ
// between old and cur. Both maps must be non-empty; otherwise nil is returned
// so legacy baselines without category hashes never emit false-positive lists.
func changedEnvCategories(old, cur map[string]string) []string {
	if len(old) == 0 || len(cur) == 0 {
		return nil
	}
	var changed []string
	for _, cat := range sortedEnvCategories {
		if old[cat] != cur[cat] {
			changed = append(changed, cat)
		}
	}
	return changed
}
