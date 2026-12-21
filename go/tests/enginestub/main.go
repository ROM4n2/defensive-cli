// Command enginestub is a test-only fake test engine used by Go integration tests.
package main

import (
	"fmt"
	"os"
	"time"
)

func main() {
	if path := os.Getenv("DFS_ENGINE_STUB_COUNTER"); path != "" {
		if file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			fmt.Fprintln(file, "start")
			file.Close()
		}
	}
	fmt.Println("1 passed")
	if raw := os.Getenv("DFS_ENGINE_STUB_SLEEP"); raw != "" {
		if duration, err := time.ParseDuration(raw); err == nil {
			time.Sleep(duration)
		}
	}
}
