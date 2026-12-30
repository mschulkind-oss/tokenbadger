package activity

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ClaudeEndpoint is the official Anthropic OAuth usage endpoint.
const ClaudeEndpoint = "https://api.anthropic.com/api/oauth/usage"

const claudeEndpoint = ClaudeEndpoint
const maxProviderBody = 64 << 10
const maxWindows = 64
const maxIgnoredKeys = 32

var windowIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
var errInvalidProviderResponse = errors.New("invalid provider response")
var windowLabels = map[string]string{
	"five_hour": "5-hour", "seven_day": "7-day", "seven_day_sonnet": "7-day Sonnet",
	"seven_day_opus": "7-day Opus", "seven_day_oauth_apps": "7-day OAuth apps", "seven_day_cowork": "7-day Cowork",
}

type providerResult struct {
	windows             []Window
	extra               *ExtraUsage
	ignoredKeys         []string
	ignoredKeysOmitted  int
	ignoredShape        map[string]string
	ignoredShapeOmitted int
}
type providerResponse struct {
	status     int
	retryAfter *float64
	result     providerResult
}
type httpDoer interface {
	Do(*http.Request) (*http.Response, error)
}

func requestClaude(ctx context.Context, token string, now time.Time, timeout time.Duration) (providerResponse, error) {
	client := newClaudeClient(timeout)
	defer client.CloseIdleConnections()
	resp, err := FetchClaudeUsageCoordinated(ctx, claudeEndpoint, token, now, client, ClaudeCoordOptions{})
	if err != nil {
		return providerResponse{}, err
	}
	return providerResponseFromClaude(resp), nil
}

func providerResponseFromClaude(resp ClaudeUsageResponse) providerResponse {
	return providerResponse{
		status:     resp.Status,
		retryAfter: resp.RetryAfter,
		result: providerResult{
			windows:             resp.Windows,
			extra:               resp.Extra,
			ignoredKeys:         resp.IgnoredKeys,
			ignoredKeysOmitted:  resp.IgnoredKeysOmitted,
			ignoredShape:        resp.IgnoredShape,
			ignoredShapeOmitted: resp.IgnoredShapeOmitted,
		},
	}
}
func newClaudeClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true}
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func doClaude(ctx context.Context, token string, now time.Time, client httpDoer) (providerResponse, error) {
	resp, _, err := doClaudeEndpoint(ctx, claudeEndpoint, token, now, client)
	return resp, err
}

// ClaudeUsageResponse is the parsed result of polling the Claude OAuth usage endpoint.
type ClaudeUsageResponse struct {
	Status              int
	RetryAfter          *float64
	Windows             []Window
	Extra               *ExtraUsage
	IgnoredKeys         []string
	IgnoredKeysOmitted  int
	IgnoredShape        map[string]string
	IgnoredShapeOmitted int
	RawBody             []byte
}

// FetchClaudeUsage polls endpoint (defaulting to ClaudeEndpoint when empty)
// using client, enforces the 64 KiB 2xx body cap without reading non-2xx
// error bodies, and parses all quota windows.
func FetchClaudeUsage(ctx context.Context, endpoint, token string, now time.Time, client *http.Client) (ClaudeUsageResponse, error) {
	if endpoint == "" {
		endpoint = ClaudeEndpoint
	}
	if client == nil {
		client = newClaudeClient(10 * time.Second)
		defer client.CloseIdleConnections()
	}
	pr, raw, err := doClaudeEndpoint(ctx, endpoint, token, now, client)
	return ClaudeUsageResponse{
		Status:              pr.status,
		RetryAfter:          pr.retryAfter,
		Windows:             pr.result.windows,
		Extra:               pr.result.extra,
		IgnoredKeys:         pr.result.ignoredKeys,
		IgnoredKeysOmitted:  pr.result.ignoredKeysOmitted,
		IgnoredShape:        pr.result.ignoredShape,
		IgnoredShapeOmitted: pr.result.ignoredShapeOmitted,
		RawBody:             raw,
	}, err
}

// ParseClaudeUsage parses a raw Claude OAuth usage JSON payload into quota windows.
func ParseClaudeUsage(data []byte) ([]Window, *ExtraUsage, error) {
	res, err := parseClaude(data)
	if err != nil {
		return nil, nil, err
	}
	return res.windows, res.extra, nil
}

func doClaudeEndpoint(ctx context.Context, endpoint, token string, now time.Time, client httpDoer) (providerResponse, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return providerResponse{}, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "tokenbadger-quota/1")
	resp, err := client.Do(req)
	if err != nil {
		return providerResponse{}, nil, err
	}
	defer resp.Body.Close()
	out := providerResponse{status: resp.StatusCode, retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), now)}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, nil, nil
	} // Never consume provider error bodies.
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderBody+1))
	if err != nil || len(data) > maxProviderBody {
		return out, nil, errInvalidProviderResponse
	}
	result, err := parseClaude(data)
	if err != nil {
		return out, nil, errInvalidProviderResponse
	}
	out.result = result
	return out, data, nil
}

func parseRetryAfter(value string, now time.Time) *float64 {
	if value == "" {
		return nil
	}
	if seconds, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && seconds >= 0 && !math.IsInf(seconds, 0) && !math.IsNaN(seconds) {
		return &seconds
	}
	if t, err := http.ParseTime(value); err == nil {
		n := t.Sub(now).Seconds()
		if n < 0 {
			n = 0
		}
		return &n
	}
	return nil
}

func parseClaude(data []byte) (providerResult, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		return providerResult{}, err
	}
	result := providerResult{windows: []Window{}}
	var unknown, ignored, shaped []string
	var nested []windowCandidate
	for id, raw := range root {
		if id == "extra_usage" {
			continue
		}
		if _, known := windowLabels[id]; known {
			continue
		}
		if windowIDPattern.MatchString(id) && hasWindowFields(raw) {
			unknown = append(unknown, id)
			continue
		}
		shaped = append(shaped, id)
		if windowIDPattern.MatchString(id) {
			if found := nestedWindows(id, raw); len(found) > 0 {
				nested = append(nested, found...)
				continue
			}
		}
		ignored = append(ignored, id)
	}
	sort.Strings(unknown)
	ids := make([]string, 0, len(windowLabels))
	for id := range windowLabels {
		if _, ok := root[id]; ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	ids = append(ids, unknown...)
	cands := make([]windowCandidate, 0, len(ids)+len(nested))
	for _, id := range ids {
		label, known := windowLabels[id]
		if !known {
			label = derivedLabel(id)
		}
		cands = append(cands, windowCandidate{id: id, label: label, raw: root[id]})
	}
	sort.Slice(nested, func(i, j int) bool { return nested[i].id < nested[j].id })
	seen := map[string]bool{}
	for _, c := range nested {
		if !seen[c.id] {
			seen[c.id] = true
			cands = append(cands, c)
		}
	}
	if len(cands) > maxWindows {
		for _, c := range cands[maxWindows:] {
			ignored = append(ignored, c.id)
		}
		cands = cands[:maxWindows]
	}
	shares := weeklyShares(root["weekly_scoped_shares"])
	for _, c := range cands {
		w, err := parseWindow(c.id, c.label, c.raw)
		if err != nil {
			return providerResult{}, err
		}
		if c.limitsSlot > 0 {
			if err := applyShare(&w, shares[c.limitsSlot-1]); err != nil {
				return providerResult{}, err
			}
		}
		result.windows = append(result.windows, w)
	}
	result.ignoredShape, result.ignoredShapeOmitted = describeShapes(root, shaped)
	result.ignoredKeys, result.ignoredKeysOmitted = boundIgnoredKeys(ignored)
	if raw, ok := root["extra_usage"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			return providerResult{}, fmt.Errorf("invalid extra usage")
		}
		x := &ExtraUsage{}
		var err error
		x.Enabled, err = boolField(obj, "is_enabled")
		if err != nil {
			return providerResult{}, err
		}
		x.UserDisabled, err = boolField(obj, "is_user_disabled")
		if err != nil {
			return providerResult{}, err
		}
		x.SpendLimitReached, err = boolField(obj, "spend_limit_reached")
		if err != nil {
			return providerResult{}, err
		}
		x.UtilizationPercent, err = numberField(obj, "utilization")
		if err != nil {
			return providerResult{}, err
		}
		if x.UtilizationPercent != nil && *x.UtilizationPercent < 0 {
			return providerResult{}, fmt.Errorf("invalid extra utilization")
		}
		x.MonthlyLimit, err = numberField(obj, "monthly_limit")
		if err != nil {
			return providerResult{}, err
		}
		x.UsedCredits, err = numberField(obj, "used_credits")
		if err != nil {
			return providerResult{}, err
		}
		if x.MonthlyLimit != nil && *x.MonthlyLimit < 0 || x.UsedCredits != nil && *x.UsedCredits < 0 {
			return providerResult{}, fmt.Errorf("invalid extra amount")
		}
		x.DecimalPlaces, err = intField(obj, "decimal_places")
		if err != nil {
			return providerResult{}, err
		}
		if x.DecimalPlaces != nil && (*x.DecimalPlaces < 0 || *x.DecimalPlaces > 9) {
			return providerResult{}, fmt.Errorf("invalid decimal places")
		}
		x.Currency, err = currencyField(obj, "currency")
		if err != nil {
			return providerResult{}, err
		}
		result.extra = x
	}
	if len(result.windows) == 0 {
		return providerResult{}, errors.New("no recognized quota fields")
	}
	return result, nil
}

func parseWindow(id, label string, raw json.RawMessage) (Window, error) {
	w := Window{ID: id, Label: label}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return w, nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return Window{}, fmt.Errorf("invalid window")
	}
	var err error
	w.UtilizationPercent, err = numberField(obj, "utilization")
	if err != nil {
		return Window{}, err
	}
	if w.UtilizationPercent == nil {
		w.UtilizationPercent, err = numberField(obj, "percent")
		if err != nil {
			return Window{}, err
		}
	}
	if w.UtilizationPercent != nil && *w.UtilizationPercent < 0 {
		return Window{}, fmt.Errorf("invalid utilization")
	}
	w.ResetsAt, err = timeField(obj, "resets_at")
	if err != nil {
		return Window{}, err
	}
	w.Available, err = boolField(obj, "available")
	if err != nil {
		return Window{}, err
	}
	w.Limit, err = numberField(obj, "limit")
	if err != nil {
		return Window{}, err
	}
	w.Remaining, err = numberField(obj, "remaining")
	if err != nil {
		return Window{}, err
	}
	w.Unit, err = safeUnitField(obj, "unit")
	if err != nil {
		return Window{}, err
	}
	amounts := &ReportedAmounts{}
	amounts.LimitDollars, err = numberField(obj, "limit_dollars")
	if err != nil {
		return Window{}, err
	}
	amounts.UsedDollars, err = numberField(obj, "used_dollars")
	if err != nil {
		return Window{}, err
	}
	amounts.RemainingDollars, err = numberField(obj, "remaining_dollars")
	if err != nil {
		return Window{}, err
	}
	if amounts.LimitDollars != nil && *amounts.LimitDollars < 0 || amounts.UsedDollars != nil && *amounts.UsedDollars < 0 || amounts.RemainingDollars != nil && *amounts.RemainingDollars < 0 {
		return Window{}, fmt.Errorf("invalid reported amount")
	}
	if amounts.LimitDollars != nil || amounts.UsedDollars != nil || amounts.RemainingDollars != nil {
		w.Reported = amounts
	}
	return w, nil
}

var windowFieldKeys = []string{"utilization", "percent", "resets_at", "available", "limit", "remaining", "unit", "limit_dollars", "used_dollars", "remaining_dollars"}

func hasWindowFields(raw json.RawMessage) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return false
	}
	for _, key := range windowFieldKeys {
		if _, ok := obj[key]; ok {
			return true
		}
	}
	return false
}

func derivedLabel(id string) string {
	parts := strings.Split(id, "_")
	var out []string
	for i := 0; i < len(parts); i++ {
		switch {
		case i == 0 && len(parts) > 1 && parts[0] == "five" && parts[1] == "hour":
			out = append(out, "5-hour")
			i++
		case i == 0 && len(parts) > 1 && parts[0] == "seven" && parts[1] == "day":
			out = append(out, "7-day")
			i++
		case parts[i] != "":
			out = append(out, strings.ToUpper(parts[i][:1])+parts[i][1:])
		}
	}
	return strings.Join(out, " ")
}

func boundIgnoredKeys(keys []string) ([]string, int) {
	sort.Strings(keys)
	var kept []string
	omitted := 0
	for _, key := range keys {
		if len(kept) < maxIgnoredKeys && windowIDPattern.MatchString(key) {
			kept = append(kept, key)
		} else {
			omitted++
		}
	}
	return kept, omitted
}

func windowBefore(a, b string) bool {
	_, aKnown := windowLabels[a]
	_, bKnown := windowLabels[b]
	if aKnown != bKnown {
		return aKnown
	}
	return a < b
}

func numberField(obj map[string]json.RawMessage, key string) (*float64, error) {
	raw, ok := obj[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var n float64
	if json.Unmarshal(raw, &n) != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return nil, fmt.Errorf("invalid numeric field")
	}
	return &n, nil
}
func boolField(obj map[string]json.RawMessage, key string) (*bool, error) {
	raw, ok := obj[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var b bool
	if json.Unmarshal(raw, &b) != nil {
		return nil, fmt.Errorf("invalid boolean field")
	}
	return &b, nil
}
func timeField(obj map[string]json.RawMessage, key string) (*time.Time, error) {
	raw, ok := obj[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, fmt.Errorf("invalid timestamp")
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil, fmt.Errorf("invalid timestamp")
	}
	t = t.UTC()
	return &t, nil
}
func intField(obj map[string]json.RawMessage, key string) (*int, error) {
	raw, ok := obj[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var i int
	if json.Unmarshal(raw, &i) != nil {
		return nil, fmt.Errorf("invalid integer")
	}
	return &i, nil
}
func currencyField(obj map[string]json.RawMessage, key string) (*string, error) {
	raw, ok := obj[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || !currencyPattern.MatchString(s) {
		return nil, fmt.Errorf("invalid currency")
	}
	return &s, nil
}
func safeUnitField(obj map[string]json.RawMessage, key string) (*string, error) {
	raw, ok := obj[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || len(s) > 16 {
		return nil, fmt.Errorf("invalid unit")
	}
	for _, r := range s {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return nil, fmt.Errorf("invalid unit")
		}
	}
	return &s, nil
}

func weeklyShares(raw json.RawMessage) map[int]map[string]json.RawMessage {
	var entries []map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	out := map[int]map[string]json.RawMessage{}
	for _, e := range entries {
		var idx float64
		if json.Unmarshal(e["limit_index"], &idx) != nil || idx < 0 || idx != math.Trunc(idx) || idx > maxProviderBody {
			continue
		}
		if _, dup := out[int(idx)]; !dup {
			out[int(idx)] = e
		}
	}
	return out
}

func applyShare(w *Window, share map[string]json.RawMessage) error {
	if share == nil {
		return nil
	}
	var err error
	if w.AllowancePercentOfWeekly, err = numberField(share, "allowance_percent_of_weekly"); err != nil {
		return err
	}
	if w.UsedPercentOfWeekly, err = numberField(share, "used_percent_of_weekly"); err != nil {
		return err
	}
	if w.AllowancePercentOfWeekly != nil && *w.AllowancePercentOfWeekly < 0 || w.UsedPercentOfWeekly != nil && *w.UsedPercentOfWeekly < 0 {
		return fmt.Errorf("invalid weekly share")
	}
	return nil
}
