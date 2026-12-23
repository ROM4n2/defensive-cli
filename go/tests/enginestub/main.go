// Command enginestub is a test-only fake test engine used by Go integration tests.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func writeCounter(path string) {
	if file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		fmt.Fprintln(file, "start")
		file.Close()
	}
}

func recordInvocation() {
	if path := os.Getenv("DFS_ENGINE_STUB_ARGV"); path != "" {
		if body, err := json.Marshal(os.Args[1:]); err == nil {
			_ = os.WriteFile(path, body, 0o644)
		}
	}
	if path := os.Getenv("DFS_ENGINE_STUB_ARGV_LOG"); path != "" {
		if body, err := json.Marshal(os.Args[1:]); err == nil {
			if file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
				fmt.Fprintln(file, string(body))
				file.Close()
			}
		}
	}
	if path := os.Getenv("DFS_ENGINE_STUB_CWD"); path != "" {
		if cwd, err := os.Getwd(); err == nil {
			_ = os.WriteFile(path, []byte(cwd), 0o644)
		}
	}
}

func argsMatch(args string) bool {
	match := os.Getenv("DFS_ENGINE_STUB_MATCH")
	return match == "" || strings.Contains(args, match)
}

func sleepIfMatched(args string) {
	raw := os.Getenv("DFS_ENGINE_STUB_SLEEP")
	if raw == "" || !argsMatch(args) {
		return
	}
	match := os.Getenv("DFS_ENGINE_STUB_SLEEP_MATCH")
	if match != "" && !strings.Contains(args, match) {
		return
	}
	if duration, err := time.ParseDuration(raw); err == nil {
		time.Sleep(duration)
	}
}

func exitIfMatched(args string) {
	raw := os.Getenv("DFS_ENGINE_STUB_EXIT")
	if raw == "" || !argsMatch(args) {
		return
	}
	match := os.Getenv("DFS_ENGINE_STUB_EXIT_MATCH")
	if match != "" && !strings.Contains(args, match) {
		return
	}
	if code, err := strconv.Atoi(raw); err == nil && code != 0 {
		os.Exit(code)
	}
}

func fakeGoMain() bool {
	if os.Getenv("DFS_ENGINE_STUB_FAKE_GO") == "" {
		return false
	}
	argv := os.Args[1:]
	if len(argv) == 0 {
		return false
	}
	switch argv[0] {
	case "env":
		executable, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		toolDir := filepath.Dir(executable)
		payload := map[string]string{
			"GOROOT": toolDir, "GOTOOLDIR": toolDir, "GOVERSION": "go1.26.0",
			"GOOS": runtime.GOOS, "GOARCH": runtime.GOARCH, "GOFLAGS": "",
			"GOEXPERIMENT": "", "GOWORK": "off", "CGO_ENABLED": "0",
			"CC": "", "CXX": "", "GOENV": "off", "GOMODCACHE": toolDir,
		}
		_ = json.NewEncoder(os.Stdout).Encode(payload)
		return true
	case "mod":
		fmt.Println(`{"Module":{"Path":"example.com/reuse"},"Go":"1.22"}`)
		return true
	case "test":
		if name := os.Getenv("DFS_ENGINE_STUB_FAIL_ENV"); name != "" && os.Getenv(name) != "" {
			fmt.Println("--- FAIL: TestExample (0.00s)")
			fmt.Println("FAIL")
			os.Exit(1)
		}
		fmt.Println("=== RUN   TestExample")
		fmt.Println("--- PASS: TestExample (0.00s)")
		fmt.Println("PASS")
		fmt.Println("ok  \texample.com/reuse\t0.001s")
		return true
	}
	return false
}

func main() {
	if path := os.Getenv("DFS_ENGINE_STUB_COUNTER"); path != "" {
		writeCounter(path)
	}
	recordInvocation()
	if fakeGoMain() {
		return
	}
	args := strings.Join(os.Args[1:], " ")
	if output, ok := os.LookupEnv("DFS_ENGINE_STUB_COLLECT_OUTPUT"); ok && strings.Contains(args, "--collect-only") {
		fmt.Print(output)
		exitIfMatched(args)
		return
	}
	output, matched := os.LookupEnv("DFS_ENGINE_STUB_OUTPUT")
	if match := os.Getenv("DFS_ENGINE_STUB_OUTPUT_MATCH"); match != "" && strings.Contains(args, match) {
		if matchOutput, ok := os.LookupEnv("DFS_ENGINE_STUB_MATCH_OUTPUT"); ok {
			output, matched = matchOutput, true
		}
	}
	if matched {
		fmt.Print(output)
	} else {
		fmt.Println("1 passed")
	}
	if stderr := os.Getenv("DFS_ENGINE_STUB_STDERR"); stderr != "" {
		fmt.Fprint(os.Stderr, stderr)
	}
	sleepIfMatched(args)
	exitIfMatched(args)
}
