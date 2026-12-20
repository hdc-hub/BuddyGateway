package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsKnownProduct(t *testing.T) {
	for _, valid := range []string{"workbuddy", "wb", "codebuddy", "cb", "workbuddy-ai", "qwenwork", "qw", " WorkBuddy "} {
		if !IsKnownProduct(valid) {
			t.Errorf("IsKnownProduct(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"", "unknown", "openai", "claude"} {
		if IsKnownProduct(invalid) {
			t.Errorf("IsKnownProduct(%q) = true, want false", invalid)
		}
	}
}

func TestStorePreservesCorruptConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	corrupt := `{"port": 8787, "workbuddyApiKey": "keep-me",`
	if err := os.WriteFile(cfgPath, []byte(corrupt), 0o600); err != nil {
		t.Fatalf("write corrupt config: %v", err)
	}
	if _, err := NewStore(dir); err == nil {
		t.Fatal("expected NewStore to fail on corrupt config.json")
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read back config: %v", err)
	}
	if string(got) != corrupt {
		t.Fatalf("corrupt config.json was modified: got %q, want %q", string(got), corrupt)
	}
}
