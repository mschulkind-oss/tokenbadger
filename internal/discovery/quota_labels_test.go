package discovery

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadQuotaLabels(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "profile.json")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"version":1,"quotaLabels":{"limits.weekly_scoped":"  Weekly (Fable) "}}`)
	if p, err := Load(path); err != nil || p.QuotaLabels["limits.weekly_scoped"] == "" {
		t.Fatal(err, p.QuotaLabels)
	}
	write(`{"version":1}`)
	if p, err := Load(path); err != nil || p.QuotaLabels != nil {
		t.Fatal(err, p.QuotaLabels)
	}
	many := map[string]string{}
	for i := 0; i < 33; i++ {
		many[fmt.Sprintf("k%d", i)] = "x"
	}
	bad := map[string]map[string]string{
		"empty key":     {"": "x"},
		"long key":      {strings.Repeat("k", 97): "x"},
		"empty label":   {"a": "   "},
		"long label":    {"a": strings.Repeat("l", 65)},
		"control label": {"a": "x\ny"},
		"too many":      many,
	}
	for name, m := range bad {
		if err := (Profile{QuotaLabels: m}).ValidateQuotaLabels(); err == nil || !strings.Contains(err.Error(), "quotaLabels") {
			t.Errorf("%s: %v", name, err)
		}
	}
	write(`{"version":1,"quotaLabels":{"a":"x\u0007"}}`)
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "quotaLabels") {
		t.Fatal(err)
	}
	ok := map[string]string{strings.Repeat("k", 96): strings.Repeat("l", 64)}
	if err := (Profile{QuotaLabels: ok}).ValidateQuotaLabels(); err != nil {
		t.Fatal(err)
	}
}
