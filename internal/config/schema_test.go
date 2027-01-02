package config

import (
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestConfigSchemaTOMLIsCommentedAndCoversAllAllowedKeys(t *testing.T) {
	schema := ConfigSchemaTOML()
	if strings.TrimSpace(schema) == "" {
		t.Fatal("schema must not be empty")
	}
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(schema), &parsed); err != nil {
		t.Fatalf("schema must parse as valid TOML: %v\n%s", err, schema)
	}
	if len(parsed) != 0 {
		t.Fatalf("schema must be commented-only (no active keys), got %v", parsed)
	}
	for _, line := range strings.Split(strings.TrimSpace(schema), "\n") {
		if line != "" && !strings.HasPrefix(line, "#") {
			t.Fatalf("schema line must start with '#': %q", line)
		}
	}

	checkKeys := func(label string, keys []string) {
		t.Helper()
		for _, key := range keys {
			if !strings.Contains(schema, key) {
				t.Errorf("schema missing %s key %q", label, key)
			}
		}
	}
	for _, sec := range sectionOrder {
		if !strings.Contains(schema, "["+sec+"]") {
			t.Errorf("schema missing section [%s]", sec)
		}
		checkKeys(sec, allowedSectionKeys[sec])
	}
	checkKeys("tests.scopes", allowedScopeKeys)
	checkKeys("tests.scopes.rules", allowedScopeRuleKeys)
	checkKeys("tests.impact", allowedImpactKeys)
	checkKeys("tests.impact.triggers", allowedImpactTriggerKeys)
	checkKeys("tests.cache", allowedCacheKeys)
	checkKeys("tests.go_modules", allowedGoModuleKeys)
	checkKeys("gate.hygiene", allowedGateHygieneKeys)
}
