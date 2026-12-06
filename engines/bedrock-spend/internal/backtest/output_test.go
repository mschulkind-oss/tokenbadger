package backtest

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestOutputPrivateAtomicNoOverwriteCancel(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	errors := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			errors <- publish(context.Background(), dir, "receipt.json", map[string]string{"status": "SYNTHETIC"})
		})
	}
	wg.Wait()
	close(errors)
	passed := 0
	for e := range errors {
		if e == nil {
			passed++
		} else if e.Error() != "output-exists" {
			t.Fatal(e)
		}
	}
	if passed != 1 {
		t.Fatal(passed)
	}
	st, e := os.Stat(filepath.Join(dir, "receipt.json"))
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if publish(ctx, dir, "cancel.json", map[string]string{"status": "pending"}) == nil {
		t.Fatal("canceled")
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 1 {
		t.Fatal("temporary leak")
	}
	if publish(context.Background(), dir, "../escape", nil) == nil {
		t.Fatal("escape")
	}
	if e = os.Chmod(dir, 0755); e != nil {
		t.Fatal(e)
	}
	if publish(context.Background(), dir, "public.json", nil) == nil {
		t.Fatal("permissions")
	}
}
func TestOutputAndInputFixedBoundaryPlusOne(t *testing.T) {
	w := &limitedWriter{w: io.Discard, n: maxBytes - 1}
	if _, e := w.Write([]byte{1}); e != nil {
		t.Fatal(e)
	}
	if _, e := w.Write([]byte{1}); e == nil {
		t.Fatal("output cap")
	}
	r := &inputs{ctx: context.Background(), rows: maxRows - 1, keys: maxKeys - 1}
	if r.row() != nil || r.key() != nil {
		t.Fatal("at bound")
	}
	if r.row() == nil || r.key() == nil {
		t.Fatal("plus one")
	}
	r = &inputs{ctx: context.Background(), decoded: maxBytes - 1}
	reader := &csvLimitReader{inputs: r, r: strings.NewReader("ab")}
	b := make([]byte, 2)
	if _, e := reader.Read(b); e == nil {
		t.Fatal("decompression cap")
	}
	r = &inputs{ctx: context.Background()}
	reader = &csvLimitReader{inputs: r, r: strings.NewReader(strings.Repeat("x", maxRecord+1))}
	b = make([]byte, maxRecord+1)
	if _, e := reader.Read(b); e == nil {
		t.Fatal("record cap")
	}
}
