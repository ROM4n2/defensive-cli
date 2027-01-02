package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
)

func TestResolveNodeImpactAdapterRejectsPnpmWorkspace(t *testing.T) {
	runTestParallel(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"scripts":{"test":"vitest run"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pnpm-workspace.yaml"), []byte("packages:\n  - 'packages/*'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, adapterCfg := range []string{"auto", "vitest"} {
		cfg := config.Config{Impact: config.ImpactConfig{Enabled: true, Adapter: adapterCfg}}
		adapter, _, mismatch := resolveNodeImpactAdapter(root, cfg)
		if adapter != "" || !strings.Contains(mismatch, "workspace declarations") {
			t.Fatalf("adapter=%q: got (adapter=%q, mismatch=%q), want empty adapter and workspace mismatch", adapterCfg, adapter, mismatch)
		}
	}
}
