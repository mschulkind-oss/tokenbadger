// Package provider reads fresh provider account reports without persisting credentials or responses.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

// HTTPClient permits isolated tests without contacting provider services.
type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

type Reader struct {
	Client HTTPClient
	// Base URLs are for tests. Production uses the fixed HTTPS endpoints.
	KiloURL, OpenRouterURL, DeepSeekURL string
	// Lookup defaults to os.Getenv and never reads credential files.
	Lookup func(string) string
	// Observations optionally supplies pre-scanned local observations for reconciliation tests.
	Observations []local.Observation
}

type Warning struct {
	Code   string `json:"code"`
	Source string `json:"source"`
	Count  int    `json:"count"`
}
type Day struct {
	Date      string `json:"date"`
	BilledUSD string `json:"billed_usd"`
	Requests  int64  `json:"requests"`
	Status    string `json:"status"` // complete, partial_day, or incomplete_provider_data
	Origin    string `json:"origin"` // activity, analytics, or kilo
}
type Account struct {
	Status          string  `json:"status"`
	ObservedAt      string  `json:"observed_at,omitempty"`
	Days            []Day   `json:"days,omitempty"`
	BalanceUSD      *string `json:"balance_usd,omitempty"`
	KeyUsageUSD     *string `json:"key_usage_usd,omitempty"` // plain-key lifetime usage; not account activity
	KeyRemainingUSD *string `json:"key_remaining_usd,omitempty"`
	// Generations are deliberately omitted from JSON: matching identifiers only live in memory.
}
type Generation struct {
	ID, Session, Model, Provider, Date   string
	BilledUSD                            string
	Requests, Prompt, Completion, Cached int64
}
type Result struct {
	Kilo       Account   `json:"kilo"`
	OpenRouter Account   `json:"openrouter"`
	DeepSeek   Account   `json:"deepseek"`
	Warnings   []Warning `json:"warnings,omitempty"`
	// Analytics is only retained in process memory for verified local response matching.
	Generations []Generation `json:"-"`
}

func (r Reader) defaults() Reader {
	if r.Client == nil {
		r.Client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if r.Lookup == nil {
		r.Lookup = os.Getenv
	}
	if r.KiloURL == "" {
		r.KiloURL = "https://api.kilo.ai"
	}
	if r.OpenRouterURL == "" {
		r.OpenRouterURL = "https://openrouter.ai"
	}
	if r.DeepSeekURL == "" {
		r.DeepSeekURL = "https://api.deepseek.com"
	}
	return r
}
func (r Reader) get(ctx context.Context, base, path, key string, dst any) error {
	return r.request(ctx, "GET", base, path, key, nil, dst)
}
func (r Reader) request(ctx context.Context, method, base, path, key string, body []byte, dst any) error {
	// Never include URL, response body, headers or underlying network errors in returned diagnostics.
	if !strings.HasPrefix(base, "https://") && !strings.HasPrefix(base, "http://127.0.0.1:") && !strings.HasPrefix(base, "http://localhost:") {
		return errors.New("invalid_endpoint")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid_endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return errors.New("request_failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("http_error")
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 8<<20))
	dec.UseNumber()
	if err = dec.Decode(dst); err != nil {
		return errors.New("invalid_json")
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return errors.New("invalid_json")
	}
	return nil
}
func warn(out *Result, source string, err error) {
	out.Warnings = append(out.Warnings, Warning{Code: err.Error(), Source: source, Count: 1})
}
func missing(out *Result, source string) { warn(out, source, errors.New("unavailable")) }
func fail(a *Account, out *Result, source string, err error) {
	a.Status = "unavailable"
	warn(out, source, err)
}
func money(v any) (string, error) { return parseMoney(v, false) }

func parseMoney(v any, allowNegative bool) (string, error) {
	var s string
	switch t := v.(type) {
	case json.Number:
		s = t.String()
	case string:
		s = t
	default:
		return "", errors.New("invalid_response")
	}
	for i, c := range s {
		if c >= '0' && c <= '9' || c == '.' || i == 0 && (c == '+' || allowNegative && c == '-') {
			continue
		}
		return "", errors.New("invalid_response")
	}
	rat, ok := new(big.Rat).SetString(s)
	if !ok || !allowNegative && rat.Sign() < 0 || !strings.ContainsAny(s, "0123456789") {
		return "", errors.New("invalid_response")
	}
	// Decimal-only input (no exponent) and at most 9 fractional places avoid rounding.
	parts := strings.Split(s, ".")
	if len(parts) > 2 || len(parts) == 2 && len(parts[1]) > 9 {
		return "", errors.New("invalid_response")
	}
	return rat.FloatString(max(0, lenFraction(s))), nil
}
func lenFraction(s string) int {
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return len(s) - i - 1
	}
	return 0
}
func add(a, b string) (string, error) {
	x, ok := new(big.Rat).SetString(a)
	if !ok {
		return "", errors.New("invalid_response")
	}
	y, ok := new(big.Rat).SetString(b)
	if !ok {
		return "", errors.New("invalid_response")
	}
	return new(big.Rat).Add(x, y).FloatString(max(lenFraction(a), lenFraction(b))), nil
}
func object(v any) (map[string]any, bool) { m, ok := v.(map[string]any); return m, ok }
func intField(v any) (int64, error) {
	var digits string
	switch n := v.(type) {
	case json.Number:
		digits = n.String()
	case string:
		digits = n // Analytics returns decimal integer metrics as strings.
	default:
		return 0, errors.New("invalid_response")
	}
	i, e := strconv.ParseInt(digits, 10, 64)
	if e != nil || i < 0 {
		return 0, errors.New("invalid_response")
	}
	return i, nil
}
func dayState(date string, now time.Time) (string, error) {
	d, e := time.Parse("2006-01-02", date)
	if e != nil || d.After(now.UTC()) {
		return "", errors.New("invalid_response")
	}
	if date == now.UTC().Format("2006-01-02") {
		return "partial_day", nil
	}
	return "complete", nil
}

// Fetch independently reads configured providers. Each warning uses a stable code and endpoint label.
// A missing key or failed endpoint cannot be interpreted as zero spend.
func (reader Reader) Fetch(ctx context.Context, asOf time.Time) Result {
	r := reader.defaults()
	now := asOf.UTC()
	out := Result{Kilo: Account{Status: "unavailable"}, OpenRouter: Account{Status: "unavailable"}, DeepSeek: Account{Status: "unavailable"}}
	stamp := now.Format(time.RFC3339)
	if key := r.Lookup("KILO_API_KEY"); key == "" {
		missing(&out, "kilo/usage")
	} else {
		var payload map[string]any
		e := r.get(ctx, r.KiloURL, "/api/profile/usage?period=all&viewType=personal", key, &payload)
		if e == nil {
			e = parseKilo(payload, now, &out.Kilo)
		}
		if e != nil {
			fail(&out.Kilo, &out, "kilo/usage", e)
		} else {
			out.Kilo.Status = "available"
			out.Kilo.ObservedAt = stamp
		}
		var balance map[string]any
		if e = r.get(ctx, r.KiloURL, "/api/profile/balance", key, &balance); e == nil {
			out.Kilo.BalanceUSD, e = parseBalance(balance)
		}
		if e != nil {
			warn(&out, "kilo/balance", e)
		}
	}
	if key := r.Lookup("DEEPSEEK_API_KEY"); key == "" {
		missing(&out, "deepseek/balance")
	} else {
		var payload map[string]any
		e := r.get(ctx, r.DeepSeekURL, "/user/balance", key, &payload)
		if e == nil {
			out.DeepSeek.BalanceUSD, e = parseDeepSeek(payload)
		}
		if e != nil {
			fail(&out.DeepSeek, &out, "deepseek/balance", e)
		} else {
			out.DeepSeek.Status = "available"
			out.DeepSeek.ObservedAt = stamp
		}
	}
	if key := r.Lookup("OPENROUTER_API_KEY"); key == "" {
		missing(&out, "openrouter/key")
	} else {
		var payload map[string]any
		e := r.get(ctx, r.OpenRouterURL, "/api/v1/key", key, &payload)
		if e == nil {
			e = parseKey(payload, &out.OpenRouter)
		}
		if e != nil {
			warn(&out, "openrouter/key", e)
		} else {
			out.OpenRouter.Status = "available"
			out.OpenRouter.ObservedAt = stamp
		}
	}
	if key := r.Lookup("OPENROUTER_MANAGEMENT_KEY"); key == "" {
		missing(&out, "openrouter/activity")
		if out.OpenRouter.Status == "available" {
			out.OpenRouter.Status = "partial"
		}
	} else {
		var payload map[string]any
		e := r.get(ctx, r.OpenRouterURL, "/api/v1/activity", key, &payload)
		if e == nil {
			e = parseActivity(payload, now, &out.OpenRouter)
		}
		if e != nil {
			warn(&out, "openrouter/activity", e)
			if out.OpenRouter.Status == "available" {
				out.OpenRouter.Status = "partial"
			} else {
				out.OpenRouter.Status = "unavailable"
			}
		} else {
			out.OpenRouter.Status = "available"
			out.OpenRouter.ObservedAt = stamp
			// Analytics is bounded to retained closed days; each grouping must agree before exposure.
			for i := range out.OpenRouter.Days {
				d := &out.OpenRouter.Days[i]
				if d.Status != "complete" {
					continue
				}
				date, _ := time.Parse("2006-01-02", d.Date)
				if now.Sub(date) > 31*24*time.Hour {
					continue
				}
				gens, err := r.analytics(ctx, key, *d)
				if err != nil {
					d.Status = "incomplete_provider_data"
					warn(&out, "openrouter/analytics", err)
				} else {
					d.Origin = "analytics"
					out.Generations = append(out.Generations, gens...)
				}
			}
		}
	}
	sort.Slice(out.Warnings, func(i, j int) bool {
		if out.Warnings[i].Source == out.Warnings[j].Source {
			return out.Warnings[i].Code < out.Warnings[j].Code
		}
		return out.Warnings[i].Source < out.Warnings[j].Source
	})
	return out
}
func parseKilo(p map[string]any, now time.Time, a *Account) error {
	rows, ok := p["usage"].([]any)
	if !ok {
		return errors.New("invalid_response")
	}
	var days []Day
	seen := map[string]bool{}
	for _, raw := range rows {
		row, ok := object(raw)
		if !ok {
			return errors.New("invalid_response")
		}
		date, ok := row["date"].(string)
		if !ok {
			return errors.New("invalid_response")
		}
		state, e := dayState(date, now)
		if e != nil {
			return e
		}
		if seen[date] {
			return errors.New("invalid_response")
		}
		seen[date] = true
		cost, e := money(row["total_cost"])
		if e != nil {
			return e
		}
		v, ok := new(big.Rat).SetString(cost)
		if !ok {
			return errors.New("invalid_response")
		}
		v.Quo(v, big.NewRat(1000000, 1))
		req, e := intField(row["request_count"])
		if e != nil {
			return e
		}
		days = append(days, Day{date, v.FloatString(lenFraction(cost) + 6), req, state, "kilo"})
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Date < days[j].Date })
	a.Days = days
	return nil
}
func parseBalance(p map[string]any) (*string, error) {
	// Kilo exposes balance in microdollars; do not assume an arbitrary nested field is USD.
	for _, name := range []string{"balance_microdollars", "balance"} {
		if v, ok := p[name]; ok {
			s, e := parseMoney(v, true)
			if e != nil {
				return nil, e
			}
			if name == "balance_microdollars" {
				r, _ := new(big.Rat).SetString(s)
				s = new(big.Rat).Quo(r, big.NewRat(1000000, 1)).FloatString(lenFraction(s) + 6)
			}
			return &s, nil
		}
	}
	return nil, errors.New("invalid_response")
}
func parseDeepSeek(p map[string]any) (*string, error) {
	if success, ok := p["is_available"].(bool); ok && !success {
		return nil, errors.New("invalid_response")
	}
	rows, ok := p["balance_infos"].([]any)
	if !ok || len(rows) == 0 {
		return nil, errors.New("invalid_response")
	}
	// Multiple currencies cannot be summed as USD.
	var found *string
	for _, raw := range rows {
		row, ok := object(raw)
		if !ok {
			return nil, errors.New("invalid_response")
		}
		currency, ok := row["currency"].(string)
		if !ok {
			return nil, errors.New("invalid_response")
		}
		if currency != "USD" {
			continue
		}
		if found != nil {
			return nil, errors.New("invalid_response")
		}
		s, e := money(row["total_balance"])
		if e != nil {
			return nil, e
		}
		found = &s
	}
	if found == nil {
		return nil, errors.New("invalid_response")
	}
	return found, nil
}
func parseKey(p map[string]any, a *Account) error {
	data, ok := object(p["data"])
	if !ok {
		return errors.New("invalid_response")
	}
	usage, e := money(data["usage"])
	if e != nil {
		return e
	}
	a.KeyUsageUSD = &usage
	if v, ok := data["limit_remaining"]; ok && v != nil {
		remaining, e := money(v)
		if e != nil {
			return e
		}
		a.KeyRemainingUSD = &remaining
	}
	return nil
}
func activityDate(raw string) string {
	if len(raw) == len("2006-01-02 00:00:00") && strings.HasSuffix(raw, " 00:00:00") {
		return raw[:10]
	}
	if len(raw) == len("2006-01-02T00:00:00Z") && strings.HasSuffix(raw, "T00:00:00Z") {
		return raw[:10]
	}
	return raw
}

func parseActivity(p map[string]any, now time.Time, a *Account) error {
	rows, ok := p["data"].([]any)
	if !ok {
		return errors.New("invalid_response")
	}
	byDay := map[string]Day{}
	for _, raw := range rows {
		row, ok := object(raw)
		if !ok {
			return errors.New("invalid_response")
		}
		rawDate, ok := row["date"].(string)
		if !ok {
			return errors.New("invalid_response")
		}
		date := activityDate(rawDate)
		state, e := dayState(date, now)
		if e != nil {
			return e
		}
		cost, e := money(row["usage"])
		if e != nil {
			return e
		}
		count, e := intField(row["requests"])
		if e != nil {
			return e
		}
		d, exists := byDay[date]
		if !exists {
			d = Day{Date: date, BilledUSD: "0", Status: state, Origin: "activity"}
		}
		d.BilledUSD, e = add(d.BilledUSD, cost)
		if e != nil {
			return e
		}
		if count > int64(^uint64(0)>>1)-d.Requests {
			return errors.New("invalid_response")
		}
		d.Requests += count
		byDay[date] = d
	}
	days := make([]Day, 0, len(byDay))
	for _, d := range byDay {
		days = append(days, d)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Date < days[j].Date })
	a.Days = days
	return nil
}

// Query one closed UTC day at a time, at most 30 days, 10,000 rows per query.
// A full page is conservatively incomplete: the API does not offer a trusted next-page cursor.
func (r Reader) analytics(ctx context.Context, key string, day Day) ([]Generation, error) {
	dims := []string{"provider", "model", "session_id"}
	sets := make([]map[string]map[string]any, 3)
	for n, dim := range dims {
		start, e := time.Parse("2006-01-02", day.Date)
		if e != nil {
			return nil, errors.New("invalid_response")
		}
		request := map[string]any{"metrics": []string{"request_count", "total_usage", "tokens_prompt", "tokens_completion", "cached_tokens"}, "dimensions": []string{"generation_id", dim}, "granularity": "day", "limit": 10000, "time_range": map[string]string{"start": start.Format(time.RFC3339), "end": start.AddDate(0, 0, 1).Format(time.RFC3339)}}
		body, _ := json.Marshal(request)
		var response map[string]any
		if e = r.request(ctx, "POST", r.OpenRouterURL, "/api/v1/analytics/query", key, body, &response); e != nil {
			return nil, e
		}
		data, ok := object(response["data"])
		if !ok {
			return nil, errors.New("incomplete_provider_data")
		}
		meta, ok := object(data["metadata"])
		if !ok {
			return nil, errors.New("incomplete_provider_data")
		}
		truncated, ok := meta["truncated"].(bool)
		if !ok || truncated {
			return nil, errors.New("incomplete_provider_data")
		}
		rows, ok := data["data"].([]any)
		if !ok || len(rows) >= 10000 {
			return nil, errors.New("incomplete_provider_data")
		}
		count, e := intField(meta["row_count"])
		if e != nil || count != int64(len(rows)) {
			return nil, errors.New("incomplete_provider_data")
		}
		set := map[string]map[string]any{}
		for _, raw := range rows {
			row, ok := object(raw)
			if !ok {
				return nil, errors.New("incomplete_provider_data")
			}
			id, ok := row["generation_id"].(string)
			if !ok || id == "" || set[id] != nil {
				return nil, errors.New("incomplete_provider_data")
			}
			value, ok := row[dim].(string)
			if !ok || value == "" {
				return nil, errors.New("incomplete_provider_data")
			}
			stamp, ok := row["created_at__day"].(string)
			if !ok {
				stamp, ok = row["date__day"].(string)
			}
			if !ok || activityDate(stamp) != day.Date {
				return nil, errors.New("incomplete_provider_data")
			}
			set[id] = row
		}
		sets[n] = set
	}
	if len(sets[0]) != len(sets[1]) || len(sets[0]) != len(sets[2]) {
		return nil, errors.New("incomplete_provider_data")
	}
	ids := make([]string, 0, len(sets[0]))
	for id := range sets[0] {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	total := "0"
	var requests int64
	gens := make([]Generation, 0, len(ids))
	for _, id := range ids {
		p := sets[0][id]
		m, ok := sets[1][id]
		if !ok {
			return nil, errors.New("incomplete_provider_data")
		}
		s, ok := sets[2][id]
		if !ok {
			return nil, errors.New("incomplete_provider_data")
		}
		for _, other := range []map[string]any{m, s} {
			for _, metric := range []string{"request_count", "total_usage", "tokens_prompt", "tokens_completion", "cached_tokens"} {
				if fmt.Sprint(p[metric]) != fmt.Sprint(other[metric]) {
					return nil, errors.New("incomplete_provider_data")
				}
			}
		}
		cost, e := money(p["total_usage"])
		if e != nil {
			return nil, errors.New("incomplete_provider_data")
		}
		req, e := intField(p["request_count"])
		if e != nil {
			return nil, errors.New("incomplete_provider_data")
		}
		prompt, e := intField(p["tokens_prompt"])
		if e != nil {
			return nil, errors.New("incomplete_provider_data")
		}
		completion, e := intField(p["tokens_completion"])
		if e != nil {
			return nil, errors.New("incomplete_provider_data")
		}
		cached, e := intField(p["cached_tokens"])
		if e != nil {
			return nil, errors.New("incomplete_provider_data")
		}
		total, _ = add(total, cost)
		requests += req
		gens = append(gens, Generation{ID: id, Session: s["session_id"].(string), Model: m["model"].(string), Provider: p["provider"].(string), Date: day.Date, BilledUSD: cost, Requests: req, Prompt: prompt, Completion: completion, Cached: cached})
	}
	// Analytics rounded per generation to 6 decimals; tolerate at most half a microdollar per row.
	a, _ := new(big.Rat).SetString(total)
	b, _ := new(big.Rat).SetString(day.BilledUSD)
	diff := new(big.Rat).Sub(a, b)
	if diff.Sign() < 0 {
		diff.Neg(diff)
	}
	if requests != day.Requests || diff.Cmp(big.NewRat(int64(len(ids)), 2000000)) > 0 {
		return nil, errors.New("incomplete_provider_data")
	}
	return gens, nil
}

// MatchGeneration returns a billed generation only for an exact ID, session and
// model match. The caller must supply the pi session-header ID, not a local
// message ID or an inferred time/model match. Unmatched account spend stays
// account-level and must not be attributed to a local repository.
func (result Result) MatchGeneration(responseID, sessionID, model string) (Generation, bool) {
	if responseID == "" || sessionID == "" || model == "" {
		return Generation{}, false
	}
	for _, g := range result.Generations {
		if g.ID == responseID && g.Session == sessionID && g.Model == model {
			return g, true
		}
	}
	return Generation{}, false
}
