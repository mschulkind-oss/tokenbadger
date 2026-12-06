package backtest

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestCLISafeFlagsAndCancellation(t *testing.T) {
	for _, args := range [][]string{{"export", "--input-root", "SECRET-ROOT"}, {"compare", "--profile", "SECRET-PROFILE"}, {"unknown"}} {
		var out, err bytes.Buffer
		if Run(context.Background(), args, &out, &err) != 2 || strings.Contains(err.String(), "SECRET") {
			t.Fatal(out.String(), err.String())
		}
	}
	var out, err bytes.Buffer
	if Run(context.Background(), []string{"--help"}, &out, &err) != 0 || !strings.Contains(out.String(), "Usage-line") {
		t.Fatal("help")
	}
	r, _, _, _, _ := fixtures(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	args := []string{"compare", "--input-root", r.root.Name(), "--scope", "scope.json", "--estimate", "estimate.json", "--out-dir", t.TempDir(), "--out", "receipt.json"}
	out.Reset()
	err.Reset()
	if Run(ctx, args, &out, &err) != 1 || err.String() != "canceled\n" {
		t.Fatal(err.String())
	}
}
