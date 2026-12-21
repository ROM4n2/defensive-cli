// Command enginestub is a test-only fake test engine used by Go integration tests.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"
)

func main() {
	if path := os.Getenv("DFS_ENGINE_STUB_COUNTER"); path != "" {
		if file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			fmt.Fprintln(file, "start")
			file.Close()
		}
	}
	if path := os.Getenv("DFS_ENGINE_STUB_ARGV"); path != "" {
		if body, err := json.Marshal(os.Args[1:]); err == nil {
			_ = os.WriteFile(path, body, 0o644)
		}
	}
	if path := os.Getenv("DFS_ENGINE_STUB_CWD"); path != "" {
		if cwd, err := os.Getwd(); err == nil {
			_ = os.WriteFile(path, []byte(cwd), 0o644)
		}
	}
	if output, ok := os.LookupEnv("DFS_ENGINE_STUB_OUTPUT"); ok {
		fmt.Print(output)
	} else {
		fmt.Println("1 passed")
	}
	if stderr := os.Getenv("DFS_ENGINE_STUB_STDERR"); stderr != "" {
		fmt.Fprint(os.Stderr, stderr)
	}
	if raw := os.Getenv("DFS_ENGINE_STUB_SLEEP"); raw != "" {
		if duration, err := time.ParseDuration(raw); err == nil {
			time.Sleep(duration)
		}
	}
	if raw := os.Getenv("DFS_ENGINE_STUB_EXIT"); raw != "" {
		if code, err := strconv.Atoi(raw); err == nil && code != 0 {
			os.Exit(code)
		}
	}
}
