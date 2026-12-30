package provider

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// EndpointPricing reflects the OpenRouter endpoint pricing structure.
type EndpointPricing struct {
	Prompt          float64 `json:"prompt"`            // $/token
	Completion      float64 `json:"completion"`        // $/token
	InputCacheRead  float64 `json:"input_cache_read"`  // $/token
	InputCacheWrite float64 `json:"input_cache_write"` // $/token
	Discount        float64 `json:"discount"`          // fraction (e.g. 0.51)
}

// EndpointInfo represents a single provider endpoint for a model on OpenRouter.
type EndpointInfo struct {
	Tag            string           `json:"tag"`
	ProviderName   string           `json:"provider_name"`
	ModelID        string           `json:"model_id"`
	ModelName      string           `json:"model_name"`
	ContextLength  int64            `json:"context_length"`
	Pricing        EndpointPricing  `json:"pricing"`
	PromptMtok     float64          `json:"prompt_mtok"`
	CompletionMtok float64          `json:"completion_mtok"`
	CacheReadMtok  float64          `json:"cache_read_mtok"`
	PPI            *float64         `json:"ppi_index,omitempty"`
	Status         int              `json:"status"`
	Uptime5m       *float64         `json:"uptime_5m,omitempty"`
	Uptime30m      *float64         `json:"uptime_30m,omitempty"`
	Uptime1d       *float64         `json:"uptime_1d,omitempty"`
	Latency30m     *PercentileStats `json:"latency_30m,omitempty"`
	Throughput30m  *PercentileStats `json:"throughput_30m,omitempty"`
}

// PercentileStats holds distribution percentiles (e.g. latency in ms or throughput in tok/s).
type PercentileStats struct {
	P50 float64 `json:"p50,omitempty"`
	P75 float64 `json:"p75,omitempty"`
	P90 float64 `json:"p90,omitempty"`
	P99 float64 `json:"p99,omitempty"`
}

// EndpointsSnapshot captures a point-in-time state of all endpoints for a model.
type EndpointsSnapshot struct {
	Model         string         `json:"model"`
	FetchedAt     time.Time      `json:"fetched_at"`
	EndpointCount int            `json:"endpoint_count"`
	Endpoints     []EndpointInfo `json:"endpoints"`
}

// EndpointEvent records a lifecycle or pricing transition for an endpoint.
type EndpointEvent struct {
	Timestamp    time.Time     `json:"timestamp"`
	Model        string        `json:"model"`
	EventType    string        `json:"event_type"` // "vanished", "appeared", "price_changed", "status_changed"
	Tag          string        `json:"tag"`
	ProviderName string        `json:"provider_name"`
	Summary      string        `json:"summary"`
	Previous     *EndpointInfo `json:"previous,omitempty"`
	Current      *EndpointInfo `json:"current,omitempty"`
}

// ComputeEndpointPPI computes the Personal Pricing Index (PPI) of an
// OpenRouter endpoint against anchor at shape, delegating to pricing.ComputePPI.
func ComputeEndpointPPI(ep EndpointPricing, shape pricing.WorkloadShape, anchor pricing.PPIAnchor) (float64, error) {
	cw := ep.InputCacheWrite * 1e6
	rates := pricing.TokenRates{
		InputPerM:      ep.Prompt * 1e6,
		OutputPerM:     ep.Completion * 1e6,
		CacheReadPerM:  ep.InputCacheRead * 1e6,
		CacheWritePerM: &cw,
	}
	return pricing.ComputePPI(rates, shape, anchor)
}

// ApplyEndpointPPI computes and sets PPI on each endpoint for the given shape
// and anchor, sorting results by PPI ascending (nil last), then PromptMtok, then Tag.
func ApplyEndpointPPI(endpoints []EndpointInfo, shape pricing.WorkloadShape, anchor pricing.PPIAnchor) error {
	for i := range endpoints {
		v, err := ComputeEndpointPPI(endpoints[i].Pricing, shape, anchor)
		if err != nil {
			return err
		}
		endpoints[i].PPI = &v
	}
	sort.Slice(endpoints, func(i, j int) bool {
		pi, pj := endpoints[i].PPI, endpoints[j].PPI
		if (pi == nil) != (pj == nil) {
			return pi != nil
		}
		if pi != nil && *pi != *pj {
			return *pi < *pj
		}
		if endpoints[i].PromptMtok != endpoints[j].PromptMtok {
			return endpoints[i].PromptMtok < endpoints[j].PromptMtok
		}
		return endpoints[i].Tag < endpoints[j].Tag
	})
	return nil
}

func formatEndpointPPI(p *float64) string {
	if p == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.4f", *p)
}

func parsePriceFloat(v any) float64 {
	if v == nil {
		return 0
	}
	switch val := v.(type) {
	case float64:
		return val
	case string:
		f, _ := strconv.ParseFloat(val, 64)
		return f
	case json.Number:
		f, _ := val.Float64()
		return f
	default:
		return 0
	}
}

func parsePercentileStats(v any) *PercentileStats {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case map[string]any:
		ps := &PercentileStats{}
		if p, ok := val["p50"].(float64); ok {
			ps.P50 = p
		}
		if p, ok := val["p75"].(float64); ok {
			ps.P75 = p
		}
		if p, ok := val["p90"].(float64); ok {
			ps.P90 = p
		}
		if p, ok := val["p99"].(float64); ok {
			ps.P99 = p
		}
		return ps
	case float64:
		return &PercentileStats{P50: val}
	case int:
		return &PercentileStats{P50: float64(val)}
	}
	return nil
}

func parseUptime(v any) *float64 {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case float64:
		return &val
	case int:
		f := float64(val)
		return &f
	}
	return nil
}

// FetchEndpoints queries OpenRouter for all provider endpoints of a model.
func FetchEndpoints(ctx context.Context, client HTTPClient, openRouterURL, model, apiKey string) ([]EndpointInfo, error) {
	if openRouterURL == "" {
		openRouterURL = "https://openrouter.ai"
	}
	if model == "" {
		model = DefaultEndpointModel
	}
	url := fmt.Sprintf("%s/api/v1/models/%s/endpoints", strings.TrimRight(openRouterURL, "/"), model)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("create endpoints request: %w", err)
	}
	req.Header.Set("User-Agent", "tokenbadger/1.0")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch endpoints from %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("openrouter endpoints status %d: %s", resp.StatusCode, string(body))
	}

	var raw struct {
		Data struct {
			Endpoints []struct {
				Name          string         `json:"name"`
				ModelID       string         `json:"model_id"`
				ModelName     string         `json:"model_name"`
				ContextLength int64          `json:"context_length"`
				ProviderName  string         `json:"provider_name"`
				Tag           string         `json:"tag"`
				Status        int            `json:"status"`
				Uptime5m      any            `json:"uptime_last_5m"`
				Uptime30m     any            `json:"uptime_last_30m"`
				Uptime1d      any            `json:"uptime_last_1d"`
				Latency30m    any            `json:"latency_last_30m"`
				Throughput30m any            `json:"throughput_last_30m"`
				Pricing       map[string]any `json:"pricing"`
			} `json:"endpoints"`
		} `json:"data"`
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode endpoints json: %w", err)
	}

	if raw.Data.Endpoints == nil {
		return nil, errors.New("OpenRouter response missing endpoint list")
	}
	var results []EndpointInfo
	for _, ep := range raw.Data.Endpoints {
		promptToken := parsePriceFloat(ep.Pricing["prompt"])
		compToken := parsePriceFloat(ep.Pricing["completion"])
		crToken := parsePriceFloat(ep.Pricing["input_cache_read"])
		cwToken := parsePriceFloat(ep.Pricing["input_cache_write"])
		disc := parsePriceFloat(ep.Pricing["discount"])

		promptMtok := promptToken * 1e6
		compMtok := compToken * 1e6
		crMtok := crToken * 1e6

		tag := ep.Tag
		if tag == "" {
			tag = ep.ProviderName
		}

		info := EndpointInfo{
			Tag:           tag,
			ProviderName:  ep.ProviderName,
			ModelID:       ep.ModelID,
			ModelName:     ep.ModelName,
			ContextLength: ep.ContextLength,
			Pricing: EndpointPricing{
				Prompt:          promptToken,
				Completion:      compToken,
				InputCacheRead:  crToken,
				InputCacheWrite: cwToken,
				Discount:        disc,
			},
			PromptMtok:     promptMtok,
			CompletionMtok: compMtok,
			CacheReadMtok:  crMtok,
			Status:         ep.Status,
			Uptime5m:       parseUptime(ep.Uptime5m),
			Uptime30m:      parseUptime(ep.Uptime30m),
			Uptime1d:       parseUptime(ep.Uptime1d),
			Latency30m:     parsePercentileStats(ep.Latency30m),
			Throughput30m:  parsePercentileStats(ep.Throughput30m),
		}
		results = append(results, info)
	}

	// Sort results by PromptMtok ascending, then CacheReadMtok, then Tag
	sort.Slice(results, func(i, j int) bool {
		if results[i].PromptMtok != results[j].PromptMtok {
			return results[i].PromptMtok < results[j].PromptMtok
		}
		if results[i].CacheReadMtok != results[j].CacheReadMtok {
			return results[i].CacheReadMtok < results[j].CacheReadMtok
		}
		return results[i].Tag < results[j].Tag
	})

	return results, nil
}

// DetectEndpointEvents compares a previous endpoint set against a current set
// and produces transition events (vanished, appeared, price_changed, status_changed).
func DetectEndpointEvents(model string, prev, curr []EndpointInfo, now time.Time) []EndpointEvent {
	prevMap := make(map[string]EndpointInfo, len(prev))
	for _, p := range prev {
		prevMap[p.Tag] = p
	}

	currMap := make(map[string]EndpointInfo, len(curr))
	for _, c := range curr {
		currMap[c.Tag] = c
	}

	var events []EndpointEvent

	// 1. Vanished endpoints: present in prev, missing from curr
	for tag, p := range prevMap {
		if _, ok := currMap[tag]; !ok {
			prevCopy := p
			events = append(events, EndpointEvent{
				Timestamp:    now,
				Model:        model,
				EventType:    "vanished",
				Tag:          tag,
				ProviderName: p.ProviderName,
				Summary:      fmt.Sprintf("Endpoint %s (%s) VANISHED from OpenRouter (was PPI=%s, prompt=$%.4f/M, cr=$%.4f/M)", tag, p.ProviderName, formatEndpointPPI(p.PPI), p.PromptMtok, p.CacheReadMtok),
				Previous:     &prevCopy,
			})
		}
	}

	// 2. Appeared and modified endpoints
	for tag, c := range currMap {
		currCopy := c
		p, ok := prevMap[tag]
		if !ok {
			events = append(events, EndpointEvent{
				Timestamp:    now,
				Model:        model,
				EventType:    "appeared",
				Tag:          tag,
				ProviderName: c.ProviderName,
				Summary:      fmt.Sprintf("Endpoint %s (%s) APPEARED on OpenRouter (PPI=%s, prompt=$%.4f/M, cr=$%.4f/M)", tag, c.ProviderName, formatEndpointPPI(c.PPI), c.PromptMtok, c.CacheReadMtok),
				Current:      &currCopy,
			})
			continue
		}

		// Check for price changes
		priceChanged := p.PromptMtok != c.PromptMtok || p.CompletionMtok != c.CompletionMtok || p.CacheReadMtok != c.CacheReadMtok || p.Pricing.InputCacheWrite != c.Pricing.InputCacheWrite || p.Pricing.Discount != c.Pricing.Discount
		if priceChanged {
			prevCopy := p
			events = append(events, EndpointEvent{
				Timestamp:    now,
				Model:        model,
				EventType:    "price_changed",
				Tag:          tag,
				ProviderName: c.ProviderName,
				Summary:      fmt.Sprintf("Endpoint %s (%s) PRICE CHANGED: prompt $%.4f->$%.4f/M, cr $%.4f->$%.4f/M, PPI %s->%s", tag, c.ProviderName, p.PromptMtok, c.PromptMtok, p.CacheReadMtok, c.CacheReadMtok, formatEndpointPPI(p.PPI), formatEndpointPPI(c.PPI)),
				Previous:     &prevCopy,
				Current:      &currCopy,
			})
		}

		// Check for status changes
		if p.Status != c.Status {
			prevCopy := p
			events = append(events, EndpointEvent{
				Timestamp:    now,
				Model:        model,
				EventType:    "status_changed",
				Tag:          tag,
				ProviderName: c.ProviderName,
				Summary:      fmt.Sprintf("Endpoint %s (%s) STATUS CHANGED: %d -> %d", tag, c.ProviderName, p.Status, c.Status),
				Previous:     &prevCopy,
				Current:      &currCopy,
			})
		}
	}

	sort.Slice(events, func(i, j int) bool {
		if events[i].Timestamp.Equal(events[j].Timestamp) {
			return events[i].Tag < events[j].Tag
		}
		return events[i].Timestamp.Before(events[j].Timestamp)
	})

	return events
}

const DefaultEndpointModel = "deepseek/deepseek-v4.1-flash-1017"
const flash1214 = "deepseek/deepseek-v4.1-flash-1214"

// PollDeepSeekEndpoints keeps the two release baselines independent. A failed
// fetch must not prevent observation of the other model on the same tick.
func PollDeepSeekEndpoints(ctx context.Context, client HTTPClient, base, apiKey, dir string) error {
	var failures []error
	for _, model := range []string{DefaultEndpointModel, flash1214} {
		if _, _, err := PollAndRecordEndpoints(ctx, client, base, model, apiKey, dir); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", model, err))
		}
	}
	return errors.Join(failures...)
}

func modelSnapshotPath(dir, model string) string {
	switch model {
	case "", DefaultEndpointModel:
		return SnapshotFilePath(dir)
	case flash1214:
		return filepath.Join(dir, "openrouter_endpoints_1214_latest.json")
	default:
		return filepath.Join(dir, fmt.Sprintf("openrouter_endpoints_%x_latest.json", sha256.Sum256([]byte(model))))
	}
}

// SnapshotFilePath returns the path to openrouter_endpoints_latest.json.
func SnapshotFilePath(durableDir string) string {
	return filepath.Join(durableDir, "openrouter_endpoints_latest.json")
}

// EventsFilePath returns the path to openrouter_endpoint_events.jsonl.
func EventsFilePath(durableDir string) string {
	return filepath.Join(durableDir, "openrouter_endpoint_events.jsonl")
}

// LoadEndpointsSnapshot reads the default model's legacy snapshot.
func LoadEndpointsSnapshot(durableDir string) (*EndpointsSnapshot, error) {
	return loadModelSnapshot(durableDir, DefaultEndpointModel)
}

func loadModelSnapshot(durableDir, model string) (*EndpointsSnapshot, error) {
	b, err := os.ReadFile(modelSnapshotPath(durableDir, model))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var snap EndpointsSnapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		return nil, fmt.Errorf("unmarshal endpoints snapshot: %w", err)
	}
	return &snap, nil
}

// SaveEndpointsSnapshot atomically replaces only the selected model's snapshot.
func SaveEndpointsSnapshot(durableDir string, snap EndpointsSnapshot) error {
	return atomicWriteJSON(durableDir, filepath.Base(modelSnapshotPath(durableDir, snap.Model)), snap)
}

// AppendEndpointEvents appends transition events to openrouter_endpoint_events.jsonl.
func AppendEndpointEvents(durableDir string, events []EndpointEvent) error {
	if len(events) == 0 {
		return nil
	}
	if err := os.MkdirAll(durableDir, 0755); err != nil {
		return err
	}
	path := EventsFilePath(durableDir)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0644)
	if err != nil {
		return err
	}
	defer f.Close()

	// Preserve an interrupted tail but never concatenate it with the next event.
	st, err := f.Stat()
	if err != nil {
		return err
	}
	var prefix []byte
	if st.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], st.Size()-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			prefix = []byte{'\n'}
		}
	}
	for _, ev := range events {
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if _, err := f.Write(append(append(prefix, b...), '\n')); err != nil {
			return err
		}
		prefix = nil
	}
	return nil
}

// ReadEndpointEvents reads the recorded events from openrouter_endpoint_events.jsonl.
func ReadEndpointEvents(durableDir string, limit int) ([]EndpointEvent, error) {
	path := EventsFilePath(durableDir)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var events []EndpointEvent
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev EndpointEvent
		if err := json.Unmarshal([]byte(line), &ev); err == nil {
			events = append(events, ev)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	if limit > 0 && len(events) > limit {
		events = events[len(events)-limit:]
	}
	return events, nil
}

// PollAndRecordEndpoints performs one endpoints fetch, detects lifecycle events against the previous snapshot,
// appends any transition events to openrouter_endpoint_events.jsonl, and saves the new snapshot.
func PollAndRecordEndpoints(ctx context.Context, client HTTPClient, openRouterURL, model, apiKey, durableDir string) ([]EndpointInfo, []EndpointEvent, error) {
	if model == "" {
		model = DefaultEndpointModel
	}
	prevSnap, err := loadModelSnapshot(durableDir, model)
	if err != nil {
		return nil, nil, err
	}

	currEndpoints, err := FetchEndpoints(ctx, client, openRouterURL, model, apiKey)
	if err != nil {
		return nil, nil, err
	}

	now := time.Now().UTC()
	var events []EndpointEvent
	if prevSnap != nil && prevSnap.Model == model {
		events = DetectEndpointEvents(model, prevSnap.Endpoints, currEndpoints, now)
		if len(events) > 0 {
			if err := AppendEndpointEvents(durableDir, events); err != nil {
				return nil, nil, err
			}
		}
	}

	currSnap := EndpointsSnapshot{
		Model:         model,
		FetchedAt:     now,
		EndpointCount: len(currEndpoints),
		Endpoints:     currEndpoints,
	}
	if err := SaveEndpointsSnapshot(durableDir, currSnap); err != nil {
		return nil, nil, err
	}

	return currEndpoints, events, nil
}
