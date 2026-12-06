package discovery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoveryCachedPlacementDoesNotResolveProducerAlias(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(state, alias); err != nil {
		t.Fatal(err)
	}
	p := Profile{Version: 1, CollectionPaths: []string{}, NativeRoots: map[string][]string{"pi": {alias}}, StateDir: state}
	if err := p.ValidateDiscoveryStateCached(); err != nil {
		t.Fatalf("cached preflight resolved producer alias: %v", err)
	}
	if err := p.ValidateDiscoveryState(); err == nil {
		t.Fatal("live guard must reject canonical source overlap")
	}
	p.StateDir = filepath.Join(alias, "cache")
	if err := p.ValidateDiscoveryStateCached(); err == nil {
		t.Fatal("cached lexical producer overlap accepted")
	}
	if _, err := os.Lstat(filepath.Join(state, "cache")); !os.IsNotExist(err) {
		t.Fatal("validation created state")
	}
}
