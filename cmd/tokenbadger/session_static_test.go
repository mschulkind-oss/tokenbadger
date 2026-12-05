package main

// The session surfaces' static honesty gates: session.js renders payload
// fields only (a list or detail value the payload does not carry fails), and
// the detail reads no content — no prompt, response, transcript, body or
// message field and no path (PC: vitals only).

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
)

// sessionReadPattern is the one spelling the scan accepts for a payload read:
// <receiver>.<field>. text_* is the module's own formatted string for a field
// it already read, so it is exempt below.
var sessionReadPattern = regexp.MustCompile(`\b(payload|p|header|row|req|lane|run|share|cost|tokens|cache)\.([a-z_][a-z0-9_]*)\b`)

// sessionLocalMembers are the members a formatted row carries that are not
// payload fields: the array members, plus `key` and `href`, which listRows
// builds from the payload's session_key and the page's scope (the row's
// identity and its one link).
var sessionLocalMembers = map[string]bool{
	"key": true, "href": true,
	"length": true, "forEach": true, "map": true, "filter": true, "slice": true,
	"sort": true, "concat": true, "join": true, "indexOf": true, "push": true,
	"getTime": true, "toISOString": true, "replace": true, "split": true,
}

func sessionPayloadTags() map[string]bool {
	tags := map[string]bool{}
	types := []reflect.Type{
		reflect.TypeOf(derive.SessionsPayload{}),
		reflect.TypeOf(derive.SessionRow{}),
		reflect.TypeOf(derive.SessionPayload{}),
		reflect.TypeOf(derive.SessionHeader{}),
		reflect.TypeOf(derive.RequestRow{}),
		reflect.TypeOf(derive.SessionLane{}),
		reflect.TypeOf(derive.SessionRun{}),
		reflect.TypeOf(derive.TokenSums{}),
		reflect.TypeOf(derive.Blended{}),
		reflect.TypeOf(derive.CacheHitRate{}),
	}
	for _, t := range types {
		for _, tag := range jsonTags(t) {
			tags[tag] = true
		}
	}
	return tags
}

func readSessionJS(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("web/static/session.js")
	if err != nil {
		t.Fatalf("session.js: %v", err)
	}
	return string(src)
}

func TestSessionEveryFieldOnScreen(t *testing.T) {
	js := readSessionJS(t)
	tags := sessionPayloadTags()

	read := map[string]bool{}
	for _, m := range sessionReadPattern.FindAllStringSubmatch(js, -1) {
		field := m[2]
		if sessionLocalMembers[field] || strings.HasPrefix(field, "text_") {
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
		t.Fatalf("session.js reads fields the payload does not carry: %v", missing)
	}

	// The header's vitals are the detail's reason to exist: a field the
	// derivation computes and the header never prints is a missing vital.
	for _, tag := range jsonTags(reflect.TypeOf(derive.SessionHeader{})) {
		if !strings.Contains(js, tag) {
			t.Fatalf("SessionHeader.%s is computed and never rendered", tag)
		}
	}
}

// TestSessionDetailNoContent is PC at the module: the detail is vitals only.
func TestSessionDetailNoContent(t *testing.T) {
	js := readSessionJS(t)
	contentKey := regexp.MustCompile(`\.(content|prompt|response|text|body|message)\b`)
	if loc := contentKey.FindString(js); loc != "" {
		t.Fatalf("session.js reads a content field (%q): the detail is vitals only", loc)
	}
	if strings.Contains(js, "/home/") {
		t.Fatalf("session.js carries a path literal")
	}
}

// TestSessionDrillLinksCarryTheKey is the static half of check 3: the three
// R2-R4 link builders add the session key as a path tail, and a row without a
// key still links the scoped list.
func TestSessionDrillLinksCarryTheKey(t *testing.T) {
	files := map[string]string{
		"brief.js":  "web/static/brief.js",
		"models.js": "web/static/models.js",
		"cache.js":  "web/static/cache.js",
	}
	for name, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		js := string(src)
		if !strings.Contains(js, "'sessions/' + row.key") {
			t.Fatalf("%s does not add the session key to its drill link", name)
		}
		if strings.Contains(js, "'sessions?key=") || strings.Contains(js, "?key=") {
			t.Fatalf("%s spells the session identity as a query key", name)
		}
	}
}
