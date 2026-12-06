package activityquota

import (
	"bytes"
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxShapeEntries  = 256
	maxShapeDepth    = 4
	maxShapeLength   = 100
	maxShapeElements = 64
	maxIDLength      = 64
)

var identifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_. -]{0,63}$`)
var shapeKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
var identifierFields = []string{"id", "key", "name", "kind", "type", "model", "scope"}
var idReplacer = strings.NewReplacer(" ", "_", ".", "_", "-", "_")

type windowCandidate struct {
	id, label  string
	raw        json.RawMessage
	limitsSlot int
}

var scopePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_. :-]{0,63}$`)
var scopeFields = []string{"model", "model_family", "name", "id", "key", "kind", "type", "label", "display_name"}
var slugRun = regexp.MustCompile(`[^a-z0-9]+`)
var limitsLabels = map[string]string{"session": "Session", "weekly_all": "Weekly (all models)"}

func normalizeIdentifier(s string) string { return idReplacer.Replace(strings.ToLower(s)) }

func titleWords(s string) string {
	var out []string
	for _, part := range strings.Split(s, "_") {
		if part != "" {
			out = append(out, strings.ToUpper(part[:1])+part[1:])
		}
	}
	return strings.Join(out, " ")
}

func elementIdentifier(obj map[string]json.RawMessage) (string, bool) {
	for _, field := range identifierFields {
		raw, ok := obj[field]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil && identifierPattern.MatchString(s) {
			return s, true
		}
	}
	return "", false
}

func nestedCandidate(top, ident string, raw json.RawMessage) (windowCandidate, bool) {
	name := normalizeIdentifier(ident)
	id := top + "." + name
	if len(id) > maxIDLength {
		return windowCandidate{}, false
	}
	return windowCandidate{id: id, label: derivedLabel(top) + " " + titleWords(name), raw: raw}, true
}

func nestedWindows(top string, raw json.RawMessage) []windowCandidate {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var out []windowCandidate
	switch trimmed[0] {
	case '[':
		var elems []json.RawMessage
		if json.Unmarshal(trimmed, &elems) != nil {
			return nil
		}
		if top == "limits" {
			return limitsWindows(elems)
		}
		for _, elem := range elems {
			var obj map[string]json.RawMessage
			if json.Unmarshal(elem, &obj) != nil || !hasWindowFields(elem) {
				continue
			}
			ident, ok := elementIdentifier(obj)
			if !ok {
				continue
			}
			if c, ok := nestedCandidate(top, ident, elem); ok {
				out = append(out, c)
			}
		}
	case '{':
		var children map[string]json.RawMessage
		if json.Unmarshal(trimmed, &children) != nil {
			return nil
		}
		keys := make([]string, 0, len(children))
		for k := range children {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !identifierPattern.MatchString(k) || !hasWindowFields(children[k]) {
				continue
			}
			if c, ok := nestedCandidate(top, k, children[k]); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

type shapeRecorder struct {
	entries map[string]string
	omitted int
}

func describeShapes(root map[string]json.RawMessage, keys []string) (map[string]string, int) {
	if len(keys) == 0 {
		return nil, 0
	}
	sort.Strings(keys)
	r := &shapeRecorder{entries: map[string]string{}}
	for _, key := range keys {
		var v any
		if json.Unmarshal(root[key], &v) != nil {
			continue
		}
		r.describe(safeKey(key), []any{v}, 1, false)
	}
	return r.entries, r.omitted
}

func safeKey(k string) string {
	if shapeKeyPattern.MatchString(k) {
		return k
	}
	return "<key>"
}

func (r *shapeRecorder) set(path, typ string) bool {
	if _, exists := r.entries[path]; exists {
		return false
	}
	if len(r.entries) >= maxShapeEntries {
		r.omitted++
		return false
	}
	r.entries[path] = typ
	return true
}

func kindOf(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case float64:
		return "number"
	case string:
		if x == "" {
			return "string:empty"
		}
		if _, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return "string:timestamp"
		}
		return "string"
	case []any:
		return "array"
	default:
		return "object"
	}
}

func (r *shapeRecorder) describe(path string, vals []any, depth int, element bool) {
	kinds := map[string]bool{}
	maxLen := 0
	hasObject, hasArray := false, false
	for _, v := range vals {
		k := kindOf(v)
		switch x := v.(type) {
		case []any:
			hasArray = true
			if len(x) > maxLen {
				maxLen = len(x)
			}
			k = "array"
		case map[string]any:
			hasObject = true
		default:
			if element && strings.HasPrefix(k, "string") {
				k = "string"
			}
		}
		kinds[k] = true
	}
	list := make([]string, 0, len(kinds))
	for k := range kinds {
		if k == "array" {
			length := strconv.Itoa(maxLen)
			if maxLen > maxShapeLength {
				length = strconv.Itoa(maxShapeLength) + "+"
			}
			k = "array[" + length + "]"
		}
		list = append(list, k)
	}
	sort.Strings(list)
	typ := strings.Join(list, "|")
	if element && len(list) > 1 {
		typ = "mixed:" + typ
	}
	if !r.set(path, typ) {
		return
	}
	if hasObject && depth < maxShapeDepth {
		var objs []map[string]any
		keySet := map[string]bool{}
		for _, v := range vals {
			if m, ok := v.(map[string]any); ok {
				objs = append(objs, m)
				for k := range m {
					keySet[k] = true
				}
			}
		}
		keys := make([]string, 0, len(keySet))
		for k := range keySet {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			var children []any
			for _, m := range objs {
				if c, ok := m[k]; ok {
					children = append(children, c)
				}
			}
			r.describe(path+"."+safeKey(k), children, depth+1, false)
		}
	}
	if hasArray {
		var elems []any
		nestedArray := false
		for _, v := range vals {
			if a, ok := v.([]any); ok {
				if len(a) > maxShapeElements {
					a = a[:maxShapeElements]
				}
				for _, e := range a {
					if _, ok := e.([]any); ok {
						nestedArray = true
					}
				}
				elems = append(elems, a...)
			}
		}
		if len(elems) == 0 {
			return
		}
		next := depth
		if nestedArray {
			next = depth + 1
		}
		r.describe(path+"[]", elems, next, true)
	}
}

func scopeValue(obj map[string]json.RawMessage) (string, bool) {
	raw, ok := obj["scope"]
	if !ok {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, scopePattern.MatchString(s)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return "", false
	}
	for _, f := range scopeFields {
		if v, ok := fields[f]; ok && json.Unmarshal(v, &s) == nil && scopePattern.MatchString(s) {
			return s, true
		}
	}
	return "", false
}

func titleCase(s string) string {
	b := []byte(s)
	start := true
	for i, c := range b {
		if start && c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
		start = c == ' ' || c == '_' || c == '-' || c == ':' || c == '.'
	}
	return string(b)
}

func limitsWindows(elems []json.RawMessage) []windowCandidate {
	var out []windowCandidate
	used := map[string]int{}
	for slot, elem := range elems {
		var obj map[string]json.RawMessage
		if json.Unmarshal(elem, &obj) != nil || !hasWindowFields(elem) {
			continue
		}
		var kind string
		if json.Unmarshal(obj["kind"], &kind) != nil || !identifierPattern.MatchString(kind) {
			ident, ok := elementIdentifier(obj)
			if !ok {
				continue
			}
			if c, ok := nestedCandidate("limits", ident, elem); ok {
				c.limitsSlot = slot + 1
				out = append(out, c)
			}
			continue
		}
		norm := normalizeIdentifier(kind)
		id := "limits." + norm
		label, known := limitsLabels[norm]
		if !known {
			label = titleWords(norm)
		}
		scope, hasScope := scopeValue(obj)
		if hasScope {
			id += "." + strings.Trim(slugRun.ReplaceAllString(strings.ToLower(scope), "_"), "_")
			if norm == "weekly_scoped" {
				label = "Weekly (" + titleCase(scope) + ")"
			} else {
				label += " (" + titleCase(scope) + ")"
			}
		} else if norm == "weekly_scoped" {
			label = "Weekly (scoped)"
		}
		if len(id) > maxIDLength-2 {
			continue
		}
		used[id]++
		if n := used[id]; n > 1 {
			id += "_" + strconv.Itoa(n)
		}
		out = append(out, windowCandidate{id: id, label: label, raw: elem, limitsSlot: slot + 1})
	}
	return out
}
