package main

// The Coordination surface's static honesty gate (acceptance check 2): every
// field coordination.js reads is a JSON tag of the coordination payload, and
// the strip and the share table print every figure their derivation computes.
// A renderer that computes a rate, a share or a dollar of its own has no
// payload field to name, so it fails here.

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
)

// coordinationReadPattern is the one spelling the scan accepts for a payload
// read: <receiver>.<field>, where the receiver is a payload value the module
// names as such. Formatting helpers hold their strings in text_* fields, so a
// formatted number is never read back as if it were a payload field.
var coordinationReadPattern = regexp.MustCompile(`\b(payload|p|d|r|run|lane|share|cost|tokens)\.([a-z_][a-z0-9_]*)\b`)

// coordinationLocalMembers are the members those receivers carry that are not
// payload fields: array members and the two route-view keys the surface
// composes before rendering.
var coordinationLocalMembers = map[string]bool{
	"length": true, "forEach": true, "map": true, "filter": true, "slice": true,
	"sort": true, "concat": true, "join": true, "indexOf": true, "push": true,
	"getTime": true, "toISOString": true, "replace": true, "split": true,
}

func jsonTags(t reflect.Type) []string {
	out := []string{}
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

// coordinationPayloadTags is every JSON tag the coordination payload structs
// carry: the surface may read these and no others.
func coordinationPayloadTags() map[string]bool {
	tags := map[string]bool{}
	types := []reflect.Type{
		reflect.TypeOf(derive.CoordinationPayload{}),
		reflect.TypeOf(derive.Rollups{}),
		reflect.TypeOf(derive.CoordinationShare{}),
		reflect.TypeOf(derive.Run{}),
		reflect.TypeOf(derive.Lane{}),
		reflect.TypeOf(derive.TokenSums{}),
		reflect.TypeOf(derive.Blended{}),
		// The lanes route is a view of the one payload; its own keys name the
		// run the lanes belong to.
		reflect.TypeOf(CoordinationLanesView{}),
	}
	for _, t := range types {
		for _, tag := range jsonTags(t) {
			tags[tag] = true
		}
	}
	return tags
}

func readCoordinationJS(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("web/static/coordination.js")
	if err != nil {
		t.Fatalf("coordination.js: %v", err)
	}
	return string(src)
}

func TestCoordinationEveryRollupOnScreen(t *testing.T) {
	js := readCoordinationJS(t)
	tags := coordinationPayloadTags()

	read := map[string]bool{}
	for _, m := range coordinationReadPattern.FindAllStringSubmatch(js, -1) {
		field := m[2]
		if coordinationLocalMembers[field] || strings.HasPrefix(field, "text_") {
			// text_* is the module's own formatted string for a payload
			// field it already read (runRows/laneRows build both).
			continue
		}
		read[field] = true
	}
	if len(read) == 0 {
		t.Fatalf("the scan read no payload field: the pattern no longer matches the module")
	}
	missing := []string{}
	for field := range read {
		if !tags[field] {
			missing = append(missing, field)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("coordination.js reads fields the payload does not carry (a computed number?): %v", missing)
	}

	// The reverse direction, for the two structs the surface renders whole:
	// a rollup the derivation computes and the page never prints is a cell
	// the owner cannot see.
	for _, typ := range []reflect.Type{reflect.TypeOf(derive.Rollups{}), reflect.TypeOf(derive.CoordinationShare{})} {
		for _, tag := range jsonTags(typ) {
			if !strings.Contains(js, tag) {
				t.Fatalf("%s.%s is computed by the derivation and never rendered", typ.Name(), tag)
			}
		}
	}
}

// TestCoordinationNoRivalRateLiteral is the static half of "no JS arithmetic
// on money, rates or tokens": the module divides nothing and prices nothing.
func TestCoordinationNoRivalRateLiteral(t *testing.T) {
	js := readCoordinationJS(t)
	for _, banned := range []string{" / 100", "* 100", "100 *", "0.00", "toFixed(2)"} {
		if strings.Contains(js, banned) {
			t.Fatalf("coordination.js computes a number (%q): every figure must be a payload field", banned)
		}
	}
	for _, word := range []string{"success rate", "quality", "effectiveness", "health", "grade"} {
		if strings.Contains(strings.ToLower(js), word) && !strings.Contains(js, "FORBIDDEN_WORDS") {
			t.Fatalf("coordination.js carries the quality vocabulary %q", word)
		}
	}
}
