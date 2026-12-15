package derive

import (
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

// Report summaries keep compaction and failed-compaction rows in their own groups rather than
// merging them into the ordinary assistant response bucket.
func TestSummarizeSeparatesCodexCompactionKinds(t *testing.T) {
	at := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	obs := []local.Observation{
		codexObs(at, "", 1000, 100),
		codexObs(at.Add(time.Minute), "compaction", 218697, 15620),
		codexObs(at.Add(2*time.Minute), "compaction_failed", 200358, 15478),
	}
	sums := Summarize(obs)
	if len(sums) != 3 {
		t.Fatalf("summaries = %d, want 3: %+v", len(sums), sums)
	}
	byKind := map[string]Summary{}
	for _, s := range sums {
		byKind[s.Kind] = s
	}
	for kind, want := range map[string]int64{"": 1000, "compaction": 218697, "compaction_failed": 200358} {
		s, ok := byKind[kind]
		if !ok || s.Units != 1 || s.Input.Value == nil || *s.Input.Value != want {
			t.Errorf("kind %q: %+v", kind, s)
		}
	}
}

func codexObs(at time.Time, kind string, in, out int64) local.Observation {
	return local.Observation{
		Agent: "pi", Provider: "openai-codex", Model: "gpt-6.3-astra", Kind: kind, Time: at,
		Tokens: local.Tokens{
			Input:  local.Token{Value: &in, Fidelity: "observed"},
			Output: local.Token{Value: &out, Fidelity: "observed"},
		},
	}
}
