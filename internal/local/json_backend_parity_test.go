package local

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestJSONBackendGoldenParity is the cross-backend golden parity test for
// the jsonMarshal/jsonUnmarshal seam. It exercises ONLY that seam, so this
// same file runs unchanged under both builds: untagged (stdlib
// encoding/json, json_backend_std.go) and -tags goccyjson (goccy/go-json,
// json_backend_goccy.go). Marshal cases assert byte-identical golden
// output; unmarshal cases assert value-identical results. Malformed-input
// cases assert only err != nil, never a concrete error type: the backends
// return different error types with identical messages (see the seam doc
// comments).
func TestJSONBackendGoldenParity(t *testing.T) {
	t.Run("marshal golden", func(t *testing.T) {
		for _, tc := range jsonBackendMarshalGolden {
			t.Run(tc.name, func(t *testing.T) {
				got, err := jsonMarshal(tc.value)
				if err != nil {
					t.Fatalf("jsonMarshal: %v", err)
				}
				if string(got) != tc.golden {
					t.Fatalf("jsonMarshal = %s, want golden %s", got, tc.golden)
				}
			})
		}
	})

	t.Run("unmarshal golden", func(t *testing.T) {
		for _, tc := range jsonBackendUnmarshalGolden {
			t.Run(tc.name, func(t *testing.T) {
				got := tc.target()
				if err := jsonUnmarshal([]byte(tc.data), got); err != nil {
					t.Fatalf("jsonUnmarshal(%s): %v", tc.data, err)
				}
				if want := tc.want(); !reflect.DeepEqual(got, want) {
					t.Fatalf("jsonUnmarshal(%s) = %#v, want %#v", tc.data, got, want)
				}
			})
		}
	})

	t.Run("malformed input errors", func(t *testing.T) {
		for _, data := range []string{
			`{"a":}`,
			`[1,`,
			`"unterminated`,
			`{`,
		} {
			var v any
			if err := jsonUnmarshal([]byte(data), &v); err == nil {
				t.Errorf("jsonUnmarshal(%s) err = nil, want non-nil", data)
			}
		}
		// Type mismatch is valid JSON but must also error (err != nil only;
		// the concrete type differs per backend).
		var usage goldenUsage
		if err := jsonUnmarshal([]byte(`{"input":"not-a-number"}`), &usage); err == nil {
			t.Error("jsonUnmarshal type mismatch into goldenUsage err = nil, want non-nil")
		}
	})
}

// goldenUsage, goldenMessage and goldenSessionLine mirror the session-line
// shape the collector actually parses: a typed record carrying a message
// with provider/model identity and int64 token-usage counts.
type goldenUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
	Reasoning  int64 `json:"reasoning,omitempty"`
}

type goldenMessage struct {
	Role       string      `json:"role"`
	Model      string      `json:"model"`
	Provider   string      `json:"provider"`
	Usage      goldenUsage `json:"usage"`
	DurationMS float64     `json:"durationMs"`
}

type goldenSessionLine struct {
	Type      string            `json:"type"`
	ID        string            `json:"id"`
	Timestamp string            `json:"timestamp"`
	Message   goldenMessage     `json:"message"`
	Tags      []string          `json:"tags,omitempty"`
	Meta      map[string]string `json:"meta,omitempty"`
	Raw       json.RawMessage   `json:"raw,omitempty"`
}

var goldenSession = goldenSessionLine{
	Type:      "message",
	ID:        "line<1>&2",
	Timestamp: "2026-10-07T18:12:00Z",
	Message: goldenMessage{
		Role:     "assistant",
		Model:    "deepseek/deepseek-v4.1-flash:floor",
		Provider: "StreamLake",
		Usage: goldenUsage{
			Input:     9007199254740993,
			Output:    4096,
			CacheRead: 1234567890123,
		},
		DurationMS: 1234.5,
	},
	Tags: []string{"era2", "floor"},
	Meta: map[string]string{"repo": "tokenbadger"},
	Raw:  json.RawMessage(`{"tokStats":{"wait":12,"e2e":340}}`),
}

const goldenSessionJSON = `{"type":"message","id":"line\u003c1\u003e\u00262","timestamp":"2026-10-07T18:12:00Z","message":{"role":"assistant","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","usage":{"input":9007199254740993,"output":4096,"cacheRead":1234567890123,"cacheWrite":0},"durationMs":1234.5},"tags":["era2","floor"],"meta":{"repo":"tokenbadger"},"raw":{"tokStats":{"wait":12,"e2e":340}}}`

var jsonBackendMarshalGolden = []struct {
	name   string
	value  any
	golden string
}{
	{
		name:   "large int64 max",
		value:  int64(9223372036854775807),
		golden: `9223372036854775807`,
	},
	{
		name:   "large int64 token counts above 2^53",
		value:  map[string]int64{"input": 9007199254740993, "output": 4096, "cacheRead": 1234567890123},
		golden: `{"cacheRead":1234567890123,"input":9007199254740993,"output":4096}`,
	},
	{
		name:   "float formatting",
		value:  []float64{0, 1.5, -2.25, 0.0098, 3.141592653589793, 1000000, 1e21, 1e-7},
		golden: `[0,1.5,-2.25,0.0098,3.141592653589793,1000000,1e+21,1e-7]`,
	},
	{
		name:   "string requiring HTML escaping",
		value:  "<a> & \"b\"\n\t",
		golden: `"\u003ca\u003e \u0026 \"b\"\n\t"`,
	},
	{
		name:   "unicode string",
		value:  "café ☃",
		golden: `"café ☃"`,
	},
	{
		name: "nested maps and slices",
		value: map[string]any{
			"b": []any{int64(1), "x", true, nil},
			"a": map[string]any{"z": []int64{3, 2, 1}, "y": "nested"},
		},
		golden: `{"a":{"y":"nested","z":[3,2,1]},"b":[1,"x",true,null]}`,
	},
	{
		name:   "RawMessage passthrough",
		value:  json.RawMessage(`{"x":1,"y":[true,null]}`),
		golden: `{"x":1,"y":[true,null]}`,
	},
	{
		name:   "nil slice and empty map",
		value:  map[string]any{"list": []string(nil), "m": map[string]int{}},
		golden: `{"list":null,"m":{}}`,
	},
	{
		name:   "session line struct",
		value:  goldenSession,
		golden: goldenSessionJSON,
	},
}

var jsonBackendUnmarshalGolden = []struct {
	name   string
	data   string
	target func() any // returns a pointer to a fresh decode target
	want   func() any // returns the same pointer type holding the expected value
}{
	{
		name:   "large int64",
		data:   `9223372036854775807`,
		target: func() any { return new(int64) },
		want: func() any {
			v := int64(9223372036854775807)
			return &v
		},
	},
	{
		name:   "large int64 token counts above 2^53",
		data:   `{"input":9007199254740993,"output":4096,"cacheRead":1234567890123,"cacheWrite":0}`,
		target: func() any { return new(goldenUsage) },
		want: func() any {
			return &goldenUsage{Input: 9007199254740993, Output: 4096, CacheRead: 1234567890123}
		},
	},
	{
		name:   "floats",
		data:   `[0,1.5,-2.25,0.0098,3.141592653589793,1000000,1e+21,1e-7]`,
		target: func() any { return new([]float64) },
		want: func() any {
			v := []float64{0, 1.5, -2.25, 0.0098, 3.141592653589793, 1000000, 1e21, 1e-7}
			return &v
		},
	},
	{
		name:   "HTML-escaped string",
		data:   `"\u003ca\u003e \u0026 \"b\"\n\t"`,
		target: func() any { return new(string) },
		want: func() any {
			v := "<a> & \"b\"\n\t"
			return &v
		},
	},
	{
		name:   "nested maps and slices",
		data:   `{"a":{"y":"nested","z":[3,2,1]},"b":[1,"x",true,null]}`,
		target: func() any { return new(map[string]any) },
		want: func() any {
			v := map[string]any{
				"a": map[string]any{"y": "nested", "z": []any{float64(3), float64(2), float64(1)}},
				"b": []any{float64(1), "x", true, nil},
			}
			return &v
		},
	},
	{
		name:   "RawMessage round-trip",
		data:   `{"id":"x","raw":{"tokStats":{"wait":12,"e2e":340}}}`,
		target: func() any { return new(goldenSessionLine) },
		want: func() any {
			return &goldenSessionLine{ID: "x", Raw: json.RawMessage(`{"tokStats":{"wait":12,"e2e":340}}`)}
		},
	},
	{
		name:   "duplicate keys last wins in map",
		data:   `{"a":1,"a":2}`,
		target: func() any { return new(map[string]int64) },
		want: func() any {
			v := map[string]int64{"a": 2}
			return &v
		},
	},
	{
		name:   "duplicate keys last wins in struct",
		data:   `{"input":1,"input":99,"output":2}`,
		target: func() any { return new(goldenUsage) },
		want: func() any {
			return &goldenUsage{Input: 99, Output: 2}
		},
	},
	{
		name:   "session line struct",
		data:   goldenSessionJSON,
		target: func() any { return new(goldenSessionLine) },
		want: func() any {
			v := goldenSession
			return &v
		},
	},
}

// TestJSONBackendRawMessageRoundTrip checks that a RawMessage decoded
// through the seam re-marshals byte-identically under either backend.
func TestJSONBackendRawMessageRoundTrip(t *testing.T) {
	var line goldenSessionLine
	if err := jsonUnmarshal([]byte(goldenSessionJSON), &line); err != nil {
		t.Fatalf("jsonUnmarshal: %v", err)
	}
	got, err := jsonMarshal(line)
	if err != nil {
		t.Fatalf("jsonMarshal: %v", err)
	}
	if string(got) != goldenSessionJSON {
		t.Fatalf("round-trip = %s, want %s", got, goldenSessionJSON)
	}
}
