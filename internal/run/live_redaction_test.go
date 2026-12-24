package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunHeartbeatAndSuccessRedactKnownSecrets(t *testing.T) {
	stub := buildEngineStub(t)
	for _, tc := range []struct {
		name, output string
		forbid       []string
		want         string
	}{
		{"key", "token=" + "sk-" + strings.Repeat("Z", 28) + "\n", []string{strings.Repeat("Z", 28)}, "[REDACTED:"},
		{"pem-body", "-----" + "BEGIN RSA PRIVATE KEY-----\n" + "synthetic-sensitive-body\n", []string{"synthetic-sensitive-body"}, "[REDACTED:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, _ := preparePytestStubRepo(t, stub, "")
			t.Setenv("DFS_ENGINE_STUB_OUTPUT", "1 passed\n"+tc.output)
			t.Setenv("DFS_ENGINE_STUB_SLEEP", "350ms")
			previous := progressInterval
			progressInterval = 50 * time.Millisecond
			defer func() { progressInterval = previous }()
			var events []string
			res := Run(Options{ExplicitCwd: repo, OnProgress: func(event ProgressEvent) {
				if event.Kind == ProgressHeartbeat && event.HasOutput {
					events = append(events, event.LastOutput)
				}
			}})
			if res.Kind != KindVerified || res.ExitCode != 0 {
				t.Fatal("verdict changed")
			}
			live := strings.Join(events, "\n")
			for _, forbidden := range tc.forbid {
				if strings.Contains(live, forbidden) || strings.Contains(res.Tail, forbidden) {
					t.Fatal("known secret exposed")
				}
			}
			if !strings.Contains(live, tc.want) || !strings.Contains(res.Tail, tc.want) {
				t.Fatalf("missing redaction; events=%d", len(events))
			}
			if !strings.Contains(res.Tail, "1 passed") {
				t.Fatal("diagnostic lost")
			}
		})
	}
}

func TestRunInvalidRedactionPolicyWithholdsLiveAndSuccess(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "")
	cfg := filepath.Join(repo, ".dfs.toml")
	f, err := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("\n[leak]\nextra_patterns = [\"[\"]\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "1 passed\nsynthetic-secret\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "350ms")
	previous := progressInterval
	progressInterval = 50 * time.Millisecond
	defer func() { progressInterval = previous }()
	var events []string
	res := Run(Options{ExplicitCwd: repo, OnProgress: func(event ProgressEvent) {
		if event.Kind == ProgressHeartbeat && event.HasOutput {
			events = append(events, event.LastOutput)
		}
	}})
	if res.Kind != KindVerified || res.ExitCode != 0 || res.LogSpill != nil {
		t.Fatal("success verdict changed")
	}
	live := strings.Join(events, "\n")
	for _, output := range []string{live, res.Tail} {
		if strings.Contains(output, "synthetic-secret") || !strings.Contains(output, "invalid [leak] extra_patterns") {
			t.Fatal("invalid policy failed open")
		}
	}
}
