package cli

import (
	"path/filepath"
	"testing"
)

func TestClaudeMetadataDefaultRootConfiguration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "relative")
	if _, _, err := effectiveConfig(options{}, fileConfig{}); err == nil {
		t.Fatal("invalid default accepted")
	}
	cfg, _, err := effectiveConfig(options{}, fileConfig{NativeRoots: map[string][]string{"claude": {}}})
	if err != nil || len(cfg.NativeRoots["claude"]) != 0 {
		t.Fatal("explicit roots did not replace default", err)
	}
	if _, _, err = effectiveConfig(options{noNative: true}, fileConfig{}); err != nil {
		t.Fatal("disabled default evaluated", err)
	}
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	cfg, _, err = effectiveConfig(options{nativeSpecs: []string{"pi=/explicit"}}, fileConfig{})
	if err != nil || cfg.NativeRoots["claude"][0] != filepath.Join(root, "projects") {
		t.Fatal("CLI fallback ignored override", cfg, err)
	}
}
