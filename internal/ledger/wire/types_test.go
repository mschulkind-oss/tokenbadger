package wire

import (
	"encoding/json"
	"testing"
	"time"
)

func TestInstantRoundTrip(t *testing.T) {
	tests := []struct{ name, in string }{
		{"millis", "2026-11-16T15:04:05.123Z"},
		{"zero millis", "2026-11-16T15:04:05.000Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var i Instant
			if err := json.Unmarshal([]byte(`"`+tt.in+`"`), &i); err != nil {
				t.Fatal(err)
			}
			out, err := json.Marshal(i)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != `"`+tt.in+`"` {
				t.Fatalf("got %s, want %q", out, tt.in)
			}
		})
	}
}

func TestInstantMarshalsUTC(t *testing.T) {
	zone := time.FixedZone("x", -5*3600)
	i := Instant(time.Date(2026, 11, 16, 10, 4, 5, 123_000_000, zone))
	out, err := json.Marshal(i)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `"2026-11-16T15:04:05.123Z"` {
		t.Fatalf("got %s", out)
	}
}

func TestNilInstantMarshalsNull(t *testing.T) {
	var p *Instant
	out, err := json.Marshal(struct {
		At *Instant `json:"at"`
	}{p})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"at":null}` {
		t.Fatalf("got %s", out)
	}
	if FromMS(nil) != nil {
		t.Fatal("FromMS(nil) must be nil")
	}
}
