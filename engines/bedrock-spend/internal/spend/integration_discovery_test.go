package spend

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationRepositoryWalkReuse(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	for i := 0; i < 100; i++ {
		if err := os.MkdirAll(filepath.Join(repo, fmt.Sprintf("code/%d/deep", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	a, err := e.update(testContext, cfg, false, AdvanceOptions{MaxLines: 1, MaxBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.update(testContext, cfg, false, AdvanceOptions{MaxLines: 1, MaxBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	if b.DiscoveryDirsChecked >= a.DiscoveryDirsChecked/2 {
		t.Fatal("repeated unchanged repository traversal", a.DiscoveryDirsChecked, b.DiscoveryDirsChecked)
	}
}
