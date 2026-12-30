package uistate

import (
	"encoding/json"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// vectorsPath is the shared vector file both this package and
// frontend/src/urlState.test.ts load, so the Go grammar and its TS mirror
// cannot drift.
func vectorsPath(t *testing.T) string {
	t.Helper()
	return "uistate_vectors.json"
}

type vectorScope struct {
	Profile   string   `json:"profile"`
	Range     string   `json:"range"`
	Since     string   `json:"since"`
	AsOf      string   `json:"as_of"`
	Projects  []string `json:"project"`
	Models    []string `json:"model"`
	Providers []string `json:"provider"`
	Harnesses []string `json:"harness"`
	Tags      []string `json:"tag"`
}

type vectorCase struct {
	Name      string      `json:"name"`
	Hash      string      `json:"hash"`
	Scope     vectorScope `json:"scope"`
	Canonical string      `json:"canonical"`
	Error     string      `json:"error"`
}

func loadVectors(t *testing.T) []vectorCase {
	t.Helper()
	b, err := os.ReadFile(vectorsPath(t))
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	var doc struct {
		Cases []vectorCase `json:"cases"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("parse vectors: %v", err)
	}
	if len(doc.Cases) == 0 {
		t.Fatal("vector file has no cases")
	}
	return doc.Cases
}

func asVectorScope(s Scope) vectorScope {
	v := vectorScope{
		Profile:   s.Profile,
		Range:     s.Range,
		Projects:  nonNil(s.Projects),
		Models:    nonNil(s.Models),
		Providers: nonNil(s.Providers),
		Harnesses: nonNil(s.Harnesses),
		Tags:      nonNil(s.Tags),
	}
	if !s.Since.IsZero() {
		v.Since = formatTime(s.Since)
	}
	if !s.AsOf.IsZero() {
		v.AsOf = formatTime(s.AsOf)
	}
	return v
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// TestVectors is the whole grammar contract: every shared vector parses to
// the documented scope or the documented error code, and every canonical
// hash is its own round-trip.
func TestVectors(t *testing.T) {
	for _, c := range loadVectors(t) {
		t.Run(c.Name, func(t *testing.T) {
			route, scope, err := ParseHash(c.Hash)
			if c.Error != "" {
				if err == nil {
					t.Fatalf("%s: want error %q, got scope %+v", c.Hash, c.Error, scope)
				}
				if err.Error() != c.Error {
					t.Fatalf("%s: error = %q, want %q", c.Hash, err.Error(), c.Error)
				}
				return
			}
			if err != nil {
				t.Fatalf("%s: unexpected error %v", c.Hash, err)
			}
			if got, want := asVectorScope(scope), c.Scope; !reflect.DeepEqual(got, want) {
				t.Fatalf("%s: scope = %+v, want %+v", c.Hash, got, want)
			}
			if got := EncodeHash(route, scope); got != c.Canonical {
				t.Fatalf("%s: encode(parse) = %q, want %q", c.Hash, got, c.Canonical)
			}
		})
	}
}

// TestQueryRepoRename: `repo` is the API name for the browser's `project`,
// and it is the only renamed pair.
func TestQueryRepoRename(t *testing.T) {
	v := url.Values{"repo": {"alpha,beta"}, "model": {"m1"}, "range": {"7d"}}
	s, err := ParseQuery(v)
	if err != nil {
		t.Fatalf("ParseQuery: %v", err)
	}
	if !reflect.DeepEqual(s.Projects, []string{"alpha", "beta"}) {
		t.Fatalf("Projects = %v", s.Projects)
	}
	enc := EncodeQuery(s)
	if enc.Get("repo") != "alpha,beta" || enc.Has("project") {
		t.Fatalf("EncodeQuery = %v, want repo only", enc)
	}
	if enc.Get("range") != "7d" || enc.Get("model") != "m1" {
		t.Fatalf("EncodeQuery dropped a param: %v", enc)
	}
}

// TestQueryDefaultsOmitted: an absent range is the 24h default and is not
// serialized, so URLs stay short and stable.
func TestQueryDefaultsOmitted(t *testing.T) {
	s, err := ParseQuery(url.Values{})
	if err != nil || s.Range != DefaultRange {
		t.Fatalf("ParseQuery({}) = %+v, %v", s, err)
	}
	if enc := EncodeQuery(s); len(enc) != 0 {
		t.Fatalf("EncodeQuery(defaults) = %v, want empty", enc)
	}
}

// TestLastSeenRejected: the token is client-only and never reaches a server
// that accepts it.
func TestLastSeenRejected(t *testing.T) {
	_, err := ParseQuery(url.Values{"range": {RangeLastSeen}})
	if err == nil || err.Error() != CodeLastSeenClientOnly {
		t.Fatalf("ParseQuery(last-seen) err = %v, want %s", err, CodeLastSeenClientOnly)
	}
}

// TestSinceAfterAsOf covers the fail-closed comparison directly.
func TestSinceAfterAsOf(t *testing.T) {
	_, err := ParseQuery(url.Values{
		"range": {RangeCustom},
		"since": {"2026-10-02T00:00:00Z"},
		"as_of": {"2026-10-01T00:00:00Z"},
	})
	if err == nil || err.Error() != CodeSinceNotBeforeAsOf {
		t.Fatalf("err = %v, want %s", err, CodeSinceNotBeforeAsOf)
	}
}

// TestCustomRangeIncomplete: missing bounds never become a silent partial
// aggregate.
func TestCustomRangeIncomplete(t *testing.T) {
	for _, v := range []url.Values{
		{"range": {RangeCustom}},
		{"range": {RangeCustom}, "since": {"2026-10-01T00:00:00Z"}},
		{"range": {RangeCustom}, "as_of": {"2026-10-02T00:00:00Z"}},
	} {
		if _, err := ParseQuery(v); err == nil || err.Error() != CodeCustomIncomplete {
			t.Fatalf("ParseQuery(%v) err = %v, want %s", v, err, CodeCustomIncomplete)
		}
	}
}

// TestEncodeHashOmitsDefaults keeps plain links plain.
func TestEncodeHashOmitsDefaults(t *testing.T) {
	if got := EncodeHash(Route{Page: "brief"}, Scope{Range: Range24h}); got != "#/brief" {
		t.Fatalf("EncodeHash = %q", got)
	}
}

// TestParseHashRejectsNonRoute: a non-dashboard hash is not a scope.
func TestParseHashRejectsNonRoute(t *testing.T) {
	if _, _, err := ParseHash("#tab-edges"); err == nil {
		t.Fatal("non-dashboard hash parsed as a route")
	}
}

// TestRouteKey pins the one identity spelling: the session key is a path tail
// on the sessions page (PA-R5-1), a tail on a page that owns no key is a
// route error, and a non-hex tail never becomes an identity.
func TestRouteKey(t *testing.T) {
	key := "0123456789abcdef01234567"
	cases := []struct {
		hash      string
		page      string
		key       string
		canonical string
		err       string
	}{
		{"#/sessions", "sessions", "", "#/sessions", ""},
		{"#/sessions/", "sessions", "", "#/sessions", ""},
		{"#/sessions/" + key, "sessions", key, "#/sessions/" + key, ""},
		{"#/sessions/" + key + "?range=7d", "sessions", key, "#/sessions/" + key + "?range=7d", ""},
		{"#/sessions/not-a-key", "", "", "", CodeRouteInvalid},
		{"#/sessions/" + strings.ToUpper(key), "", "", "", CodeRouteInvalid},
		{"#/sessions/" + key + "0", "", "", "", CodeRouteInvalid},
		{"#/sessions/a/b", "", "", "", CodeRouteInvalid},
		{"#/brief/" + key, "", "", "", CodeRouteInvalid},
		{"#/coordination/" + key, "", "", "", CodeRouteInvalid},
	}
	for _, c := range cases {
		route, scope, err := ParseHash(c.hash)
		if c.err != "" {
			if err == nil || err.Error() != c.err {
				t.Fatalf("%s: err = %v, want %s", c.hash, err, c.err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: unexpected error %v", c.hash, err)
		}
		if route.Page != c.page || route.Key != c.key {
			t.Fatalf("%s: route = %+v, want page %q key %q", c.hash, route, c.page, c.key)
		}
		if scope.Range == "" {
			t.Fatalf("%s: scope lost its range: %+v", c.hash, scope)
		}
		// The tail survives a canonical rebuild, so a copied detail link is
		// the same page.
		if got := EncodeHash(route, scope); got != c.canonical {
			t.Fatalf("%s: encode(parse) = %q, want %q", c.hash, got, c.canonical)
		}
	}
	// The API query form carries no identity: a session is named in the path,
	// never in `?key=`.
	if _, err := ParseQuery(url.Values{"key": {key}}); err != nil {
		t.Fatalf("ParseQuery: %v", err)
	}
	if enc := EncodeQuery(Scope{Range: Range24h}); enc.Has("key") {
		t.Fatalf("EncodeQuery grew a key param: %v", enc)
	}
}

// TestQueryProfileHarnessToday verifies profile, multi-value harness, and
// RangeToday in ParseQuery and EncodeQuery.
func TestQueryProfileHarnessToday(t *testing.T) {
	v := url.Values{
		"profile": {"all"},
		"range":   {RangeToday},
		"harness": {"pi,claude-code", "codex"},
	}
	s, err := ParseQuery(v)
	if err != nil {
		t.Fatalf("ParseQuery: %v", err)
	}
	if s.Profile != "all" {
		t.Fatalf("Profile = %q, want %q", s.Profile, "all")
	}
	if s.Range != RangeToday {
		t.Fatalf("Range = %q, want %q", s.Range, RangeToday)
	}
	if want := []string{"claude-code", "codex", "pi"}; !reflect.DeepEqual(s.Harnesses, want) {
		t.Fatalf("Harnesses = %v, want %v", s.Harnesses, want)
	}
	enc := EncodeQuery(s)
	if enc.Get("profile") != "all" || enc.Get("range") != "today" || enc.Get("harness") != "claude-code,codex,pi" {
		t.Fatalf("EncodeQuery = %v", enc)
	}
}

// TestConvergedAndLegacyPages verifies converged route page classification
// and legacy redirect compatibility.
func TestConvergedAndLegacyPages(t *testing.T) {
	converged := []string{
		PageToday, PageActivity, PageQuota, PageProjects,
		PageModels, PageCache, PageCoordination, PageSessions,
	}
	for _, p := range converged {
		if !IsConvergedPage(p) || !IsValidPage(p) || IsLegacyPage(p) {
			t.Fatalf("page %q classification wrong: converged=%v legacy=%v valid=%v",
				p, IsConvergedPage(p), IsLegacyPage(p), IsValidPage(p))
		}
		if _, _, err := ParseHash("#/" + p); err != nil {
			t.Fatalf("ParseHash(#/%s): %v", p, err)
		}
	}
	for _, p := range []string{"brief", "explore", "breakdown", "performance", "calibration", "edges", "sources"} {
		if IsConvergedPage(p) || !IsLegacyPage(p) || !IsValidPage(p) {
			t.Fatalf("legacy page %q classification wrong", p)
		}
		if _, _, err := ParseHash("#/" + p); err != nil {
			t.Fatalf("ParseHash(#/%s): %v", p, err)
		}
	}
	if _, _, err := ParseHash("#/unknown-page"); err == nil || err.Error() != CodeRouteInvalid {
		t.Fatalf("ParseHash(#/unknown-page) err = %v, want %s", err, CodeRouteInvalid)
	}
}

func TestRangeWindowSinceToday(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	asOf := time.Date(2026, 12, 7, 15, 30, 0, 0, loc)
	got := RangeWindowSince(RangeToday, asOf)
	want := time.Date(2026, 12, 7, 0, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Fatalf("RangeWindowSince(today) = %v, want %v", got, want)
	}
	if got8h := RangeWindowSince(Range8h, asOf); !got8h.Equal(asOf.Add(-8 * time.Hour)) {
		t.Fatalf("RangeWindowSince(8h) = %v, want %v", got8h, asOf.Add(-8*time.Hour))
	}
}
