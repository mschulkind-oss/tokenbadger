// Package uistate is the one URL-state grammar (design §2): the scope a
// browser hash and an API query both carry, with the same parse rules.
// It imports stdlib only; frontend/src/urlState.ts mirrors it against the
// shared vectors in internal/uistate/uistate_vectors.json.
package uistate

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Range presets (design §2.1). "last-seen" is a client-only token: the
// browser resolves it to a concrete since/as_of and the server rejects it.
const (
	RangeLastSeen = "last-seen"
	RangeToday    = "today"
	Range8h       = "8h"
	Range24h      = "24h"
	Range7d       = "7d"
	Range30d      = "30d"
	RangeCustom   = "custom"

	// DefaultRange is the absent-range default.
	DefaultRange = Range24h
)

// Converged route page names (design §3).
const (
	PageToday        = "today"
	PageActivity     = "activity"
	PageQuota        = "quota"
	PageProjects     = "projects"
	PageModels       = "models"
	PageCache        = "cache"
	PageCoordination = "coordination"
	PageSessions     = "sessions"
)

// Error codes. They are the JSON `error` value a handler returns, and the
// string a caller compares, so they are stable identifiers rather than prose.
const (
	CodeRangeInvalid       = "range_invalid"
	CodeCustomIncomplete   = "custom_range_incomplete"
	CodeSinceNotBeforeAsOf = "since_not_before_as_of"
	CodeTimestampInvalid   = "timestamp_invalid"
	CodeLastSeenClientOnly = "last_seen_client_only"
	CodeHashInvalid        = "hash_invalid"
	CodeRouteInvalid       = "route_invalid"
)

// Error is a parse failure carrying its stable code.
type Error struct {
	Code string
}

func (e *Error) Error() string { return e.Code }

func codeError(code string) error { return &Error{Code: code} }

// Scope is the global range + dimension scope (design §2.1, redesign §4.1).
// Empty Profile means the server's active/default profile; empty lists mean
// "all"; a zero Since means "open start"; a zero AsOf means "now".
type Scope struct {
	Profile   string
	Range     string
	Since     time.Time
	AsOf      time.Time
	Projects  []string
	Models    []string
	Providers []string
	Harnesses []string
	Tags      []string
}

// Route is the page a hash names ("brief", "explore", …) plus the identity a
// page may carry in its path tail: #/sessions/<key> (PA-R5-1). Key is empty
// on every other page and on the list form #/sessions.
type Route struct {
	Page string
	Key  string
}

// convergedPages are the top-level converged routes plus session drill.
var convergedPages = map[string]bool{
	PageToday:        true,
	PageActivity:     true,
	PageQuota:        true,
	PageProjects:     true,
	PageModels:       true,
	PageCache:        true,
	PageCoordination: true,
	PageSessions:     true,
}

// legacyPages are retained for redirect compatibility in the browser shell.
var legacyPages = map[string]bool{
	"brief":       true,
	"explore":     true,
	"breakdown":   true,
	"performance": true,
	"calibration": true,
	"edges":       true,
	"sources":     true,
}

// IsConvergedPage reports whether page is one of the converged route names.
func IsConvergedPage(page string) bool { return convergedPages[page] }

// IsLegacyPage reports whether page is a legacy route retained for redirects.
func IsLegacyPage(page string) bool { return legacyPages[page] }

// IsValidPage reports whether page is either a converged or legacy route.
func IsValidPage(page string) bool { return convergedPages[page] || legacyPages[page] }

// routeKeyPages are the pages whose path may carry an identity tail. A tail
// on any other page is a route error, not a silently ignored segment.
var routeKeyPages = map[string]bool{PageSessions: true}

// routeKeyShape is the only identity a route accepts: the 24 lowercase hex
// characters derive.SessionKey emits. A raw session id never appears in a
// hash.
var routeKeyShape = regexp.MustCompile(`^[0-9a-f]{24}$`)

var rangeTokens = map[string]bool{
	RangeLastSeen: true,
	RangeToday:    true,
	Range8h:       true,
	Range24h:      true,
	Range7d:       true,
	Range30d:      true,
	RangeCustom:   true,
}

// ParseQuery parses the API query form. `repo` is the API name for the
// browser's `project`; that is the only renamed pair.
func ParseQuery(v url.Values) (Scope, error) {
	return parse(v.Get("profile"), v.Get("range"), v.Get("since"), v.Get("as_of"),
		v["repo"], v["model"], v["provider"], v["harness"], v["tag"])
}

// EncodeQuery serializes a scope in the API query form. Defaults are
// omitted; `since` is emitted only for a custom range, because it is
// ignored outside one.
func EncodeQuery(s Scope) url.Values {
	v := url.Values{}
	for k, val := range scopeFields(s, "repo") {
		if val != "" {
			v.Set(k, val)
		}
	}
	return v
}

// ParseHash parses the browser form ("#/brief?range=8h&project=a,b").
// Unknown params are ignored here: they belong to a page's own layer
// (url_state.js SPECS), not to the canonical scope.
func ParseHash(hash string) (Route, Scope, error) {
	h := hash
	if !strings.HasPrefix(h, "#/") {
		return Route{}, Scope{}, codeError(CodeHashInvalid)
	}
	h = h[2:]
	page, rawQuery := h, ""
	if i := strings.IndexByte(h, '?'); i >= 0 {
		page, rawQuery = h[:i], h[i+1:]
	}
	page = strings.TrimSuffix(page, "/")
	if page == "" {
		return Route{}, Scope{}, codeError(CodeRouteInvalid)
	}
	// The identity is a path tail, not a query key: one spelling for one
	// session, and a page that does not own a key cannot grow one by accident.
	key := ""
	if i := strings.IndexByte(page, '/'); i >= 0 {
		page, key = page[:i], page[i+1:]
		if !routeKeyPages[page] || !routeKeyShape.MatchString(key) {
			return Route{}, Scope{}, codeError(CodeRouteInvalid)
		}
	}
	if !IsValidPage(page) {
		return Route{}, Scope{}, codeError(CodeRouteInvalid)
	}
	v := url.Values{}
	for _, kv := range strings.Split(rawQuery, "&") {
		if kv == "" {
			continue
		}
		k, val := kv, ""
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k, val = kv[:i], kv[i+1:]
		}
		dk, err := url.QueryUnescape(k)
		if err != nil {
			continue // Malformed escape: drop the pair, keep the rest.
		}
		dv, err := url.QueryUnescape(val)
		if err != nil {
			continue
		}
		v.Add(dk, dv)
	}
	scope, err := parse(v.Get("profile"), v.Get("range"), v.Get("since"), v.Get("as_of"),
		v["project"], v["model"], v["provider"], v["harness"], v["tag"])
	if err != nil {
		return Route{}, Scope{}, err
	}
	return Route{Page: page, Key: key}, scope, nil
}

// EncodeHash serializes a scope into a page hash. The parameter order is
// fixed (range, project, model, provider, tag, since, as_of) and defaults
// are omitted, so a canonical hash is its own round-trip.
func EncodeHash(r Route, s Scope) string {
	fields := scopeFields(s, "project")
	parts := make([]string, 0, len(fields))
	for _, k := range paramOrder {
		if fields[k] == "" {
			continue
		}
		parts = append(parts, escapeParam(k)+"="+escapeParam(fields[k]))
	}
	page := r.Page
	if r.Key != "" && routeKeyPages[r.Page] {
		page = r.Page + "/" + r.Key
	}
	if len(parts) == 0 {
		return "#/" + page
	}
	return "#/" + page + "?" + strings.Join(parts, "&")
}

// escapeParam escapes only what would break the grammar (& = ? # % + and
// space), leaving commas and colons readable: the canonical hashes in
// uistate_vectors.json are written the way a browser address bar shows them,
// and the JS mirror escapes identically.
func escapeParam(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case ' ':
			b.WriteString("%20")
		case '&', '=', '?', '#', '%', '+':
			b.WriteString(fmt.Sprintf("%%%02X", r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// paramOrder is the canonical serialization order shared with the JS mirror.
var paramOrder = []string{"profile", "range", "project", "model", "provider", "harness", "tag", "since", "as_of"}

// scopeFields renders a scope as param-name -> string. projectKey is
// "project" for the hash form and "repo" for the API form.
func scopeFields(s Scope, projectKey string) map[string]string {
	f := map[string]string{projectKey: strings.Join(normalize(s.Projects), ",")}
	if p := strings.TrimSpace(s.Profile); p != "" {
		f["profile"] = p
	}
	f["model"] = strings.Join(normalize(s.Models), ",")
	f["provider"] = strings.Join(normalize(s.Providers), ",")
	f["harness"] = strings.Join(normalize(s.Harnesses), ",")
	f["tag"] = strings.Join(normalize(s.Tags), ",")
	rng := s.Range
	if rng == "" {
		rng = DefaultRange
	}
	if rng != DefaultRange {
		f["range"] = rng
	}
	if rng == RangeCustom {
		f["since"] = formatTime(s.Since)
		f["as_of"] = formatTime(s.AsOf)
	} else if !s.AsOf.IsZero() {
		// as_of pins a preset's evaluation instant, so it survives.
		f["as_of"] = formatTime(s.AsOf)
	}
	return f
}

func parse(profile, rangeToken, since, asOf string, projects, models, providers, harnesses, tags []string) (Scope, error) {
	s := Scope{
		Profile:   strings.TrimSpace(profile),
		Range:     strings.TrimSpace(rangeToken),
		Projects:  normalize(projects),
		Models:    normalize(models),
		Providers: normalize(providers),
		Harnesses: normalize(harnesses),
		Tags:      normalize(tags),
	}
	if s.Range == "" {
		s.Range = DefaultRange
	}
	if !rangeTokens[s.Range] {
		return Scope{}, codeError(CodeRangeInvalid)
	}
	if s.Range == RangeLastSeen {
		// The server never receives this token (design §2.5).
		return Scope{}, codeError(CodeLastSeenClientOnly)
	}
	if s.Range == RangeCustom {
		if strings.TrimSpace(since) == "" || strings.TrimSpace(asOf) == "" {
			return Scope{}, codeError(CodeCustomIncomplete)
		}
		sinceT, err := parseTime(since)
		if err != nil {
			return Scope{}, err
		}
		asOfT, err := parseTime(asOf)
		if err != nil {
			return Scope{}, err
		}
		if !sinceT.Before(asOfT) {
			return Scope{}, codeError(CodeSinceNotBeforeAsOf)
		}
		s.Since, s.AsOf = sinceT, asOfT
		return s, nil
	}
	// Rule 2: since is ignored outside custom; as_of still pins the instant.
	if strings.TrimSpace(asOf) != "" {
		asOfT, err := parseTime(asOf)
		if err != nil {
			return Scope{}, err
		}
		s.AsOf = asOfT
	}
	return s, nil
}

func parseTime(v string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(v))
	if err != nil {
		return time.Time{}, codeError(CodeTimestampInvalid)
	}
	return t.UTC(), nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// normalize splits comma-separated values, accepts repeated keys, trims
// spaces, drops empties and de-duplicates while keeping first-seen order.
func normalize(values []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" || seen[part] {
				continue
			}
			seen[part] = true
			out = append(out, part)
		}
	}
	sort.Strings(out)
	return out
}

// RangeWindow returns a fixed-width preset's duration. last-seen is client-only
// and has no server window; today is calendar-anchored (local midnight of the
// evaluation instant) and must be resolved via RangeWindowSince rather than
// asOf.Add(-RangeWindow(RangeToday)). Unknown tokens default to 24h.
func RangeWindow(token string) time.Duration {
	switch token {
	case Range8h:
		return 8 * time.Hour
	case Range7d:
		return 7 * 24 * time.Hour
	case Range30d:
		return 30 * 24 * time.Hour
	default:
		return 24 * time.Hour
	}
}

// RangeWindowSince resolves the lower bound [since, asOf] for a preset token.
// For RangeToday it returns midnight on asOf's calendar date in asOf's location;
// for fixed-width presets it subtracts RangeWindow(token) from asOf.
func RangeWindowSince(token string, asOf time.Time) time.Time {
	if token == RangeToday {
		y, m, d := asOf.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, asOf.Location())
	}
	return asOf.Add(-RangeWindow(token))
}
