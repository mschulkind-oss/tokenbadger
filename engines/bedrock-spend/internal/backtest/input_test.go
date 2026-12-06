package backtest

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtures(t *testing.T) (*inputs, scope, string, estimate, string) {
	t.Helper()
	root := t.TempDir()
	err := filepath.WalkDir("testdata", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		rel, _ := filepath.Rel("testdata", p)
		target := filepath.Join(root, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		return os.WriteFile(target, b, 0600)
	})
	if err != nil {
		t.Fatal(err)
	}
	r, e := openInputs(context.Background(), root)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.root.Close() })
	s, sh, e := loadScope(r, "scope.json")
	if e != nil {
		t.Fatal(e)
	}
	var est estimate
	eh, e := r.json("estimate.json", maxBytes, &est)
	if e != nil {
		t.Fatal(e)
	}
	return r, s, sh, est, eh
}
func writeJSON(t *testing.T, r *inputs, name string, v any) {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(r.root.Name(), name), b, 0600); e != nil {
		t.Fatal(e)
	}
	delete(r.identities, name)
}
func editCSV(t *testing.T, r *inputs, modify func([][]string) [][]string) {
	t.Helper()
	var d delivery
	if _, e := r.json("delivery-a.json", maxRecord, &d); e != nil {
		t.Fatal(e)
	}
	for _, entry := range d.Files {
		path := filepath.Join(r.root.Name(), entry.Path)
		f, e := os.Open(path)
		if e != nil {
			t.Fatal(e)
		}
		rows, e := csv.NewReader(f).ReadAll()
		f.Close()
		if e != nil {
			t.Fatal(e)
		}
		rows = modify(rows)
		f, e = os.Create(path)
		if e != nil {
			t.Fatal(e)
		}
		w := csv.NewWriter(f)
		if e = w.WriteAll(rows); e != nil {
			t.Fatal(e)
		}
		f.Close()
	}
	for i := range d.Files {
		b, e := os.ReadFile(filepath.Join(r.root.Name(), d.Files[i].Path))
		if e != nil {
			t.Fatal(e)
		}
		d.Files[i].SHA256 = digest(b)
		d.Files[i].Bytes = int64(len(b))
		delete(r.identities, d.Files[i].Path)
	}
	writeJSON(t, r, "delivery-a.json", d)
}
func TestInputDuplicateJSONAndPointers(t *testing.T) {
	for _, b := range []string{`{"version":1,"version":1}`, `{"nested":{"a":1,"a":2}}`, `{} {}`, `[1,]`} {
		if uniqueJSON([]byte(b)) == nil {
			t.Fatal(b)
		}
	}
	v := map[string]any{"a/b": map[string]any{"~": []any{"ok"}}}
	p, e := pointer(v, "/a~1b/~0/0")
	if e != nil || p != "ok" {
		t.Fatal(p, e)
	}
	for _, s := range []string{"a", "/~2", "/a~1b/~0/01", "/a~1b/~0/-", "/missing"} {
		if _, e = pointer(v, s); e == nil {
			t.Fatal(s)
		}
	}
}
func TestInputManifestCompleteImmutable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*delivery)
	}{{"extra", func(d *delivery) { d.Files = append(d.Files, d.Files[0]) }}, {"missing", func(d *delivery) { d.Files = d.Files[:1] }}, {"hash", func(d *delivery) { d.Files[0].SHA256 = strings.Repeat("0", 64) }}, {"bytes", func(d *delivery) { d.Files[0].Bytes++ }}, {"pointer", func(d *delivery) { d.Manifest.FilesPointer = "/missing" }}, {"alias", func(d *delivery) { d.Columns["product_sku"] = d.Columns["pricing_unit"] }}, {"partition", func(d *delivery) { d.Partition = "2026-09" }}, {"parent", func(d *delivery) { d.Files[0].Path = "../secret" }}} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, sh, e, eh := fixtures(t)
			var d delivery
			if _, err := r.json("delivery-a.json", maxRecord, &d); err != nil {
				t.Fatal(err)
			}
			tc.mutate(&d)
			writeJSON(t, r, "delivery-a.json", d)
			if _, err := compare(r, s, sh, e, eh, "delivery-a.json", ""); err == nil {
				t.Fatal("admitted")
			}
		})
	}
}
func TestInputConfinementChangeAndByteCap(t *testing.T) {
	r, _, _, _, _ := fixtures(t)
	if err := os.Symlink("scope.json", filepath.Join(r.root.Name(), "link.json")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"link.json", "../scope.json", "/scope.json", "source-a/../scope.json"} {
		if f, e := r.open(p); e == nil {
			f.Close()
			t.Fatal(p)
		}
	}
	if err := os.WriteFile(filepath.Join(r.root.Name(), "scope.json"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if r.verify() == nil {
		t.Fatal("change")
	}
	r2, e := openInputs(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer r2.root.Close()
	f, e := r2.root.Create("oversized")
	if e != nil {
		t.Fatal(e)
	}
	if e = f.Truncate(maxBytes + 1); e != nil {
		t.Fatal(e)
	}
	f.Close()
	if _, e = r2.open("oversized"); e == nil {
		t.Fatal("cap")
	}
}
