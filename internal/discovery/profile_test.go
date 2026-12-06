package discovery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultNewYorkTimezone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	for _, body := range []string{"", `{"version":1}`, `{"version":1,"timezone":""}`} {
		if body != "" {
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		p, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if p.Timezone != "America/New_York" {
			t.Fatalf("default timezone = %q for %q", p.Timezone, body)
		}
	}
	zone, err := Zone("")
	if err != nil || zone.String() != "America/New_York" {
		t.Fatal(zone, err)
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"timezone":"Asia/Kolkata"}`), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(path)
	if err != nil || p.Timezone != "Asia/Kolkata" {
		t.Fatal("explicit zone changed", p, err)
	}
}

func TestProfileNoImplicitInventoryAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "profile.json")
	p, e := Load(path)
	if e != nil {
		t.Fatal(e)
	}
	r, e := p.Roots(nil, nil, "")
	if e != nil || len(r) != 0 {
		t.Fatal(r, e)
	}
	p.Workspaces = []string{t.TempDir()}
	p.Timezone = "America/New_York"
	if e = Save(path, p); e != nil {
		t.Fatal(e)
	}
	q, e := Load(path)
	if e != nil || len(q.Workspaces) != 1 || q.Timezone != p.Timezone {
		t.Fatal(q, e)
	}
}
func TestWriterLockAndUnsafePaths(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	unlock, e := Lock(dir)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = Lock(dir); e == nil {
		t.Fatal("concurrent writer accepted")
	}
	unlock()
	again, e := Lock(dir)
	if e != nil {
		t.Fatal(e)
	}
	again()
	link := filepath.Join(t.TempDir(), "link")
	if e = os.Symlink(dir, link); e != nil {
		t.Fatal(e)
	}
	if _, e = Lock(link); e == nil {
		t.Fatal("linked state accepted")
	}
}
func TestProfileRejectsUnknownVersionZoneAndPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	for _, body := range []string{`{"version":2}`, `{"version":1,"timezone":"invalid-zone"}`, `{"version":1,"stateDir":"relative"}`} {
		if e := os.WriteFile(path, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := Load(path); e == nil {
			t.Fatal(body)
		}
	}
	if e := os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := Load(path); e == nil {
		t.Fatal("public profile accepted")
	}
}
