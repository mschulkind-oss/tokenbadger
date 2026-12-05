package provider

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mockHTTPClient struct {
	doFunc func(*http.Request) (*http.Response, error)
}

func (m *mockHTTPClient) Do(req *http.Request) (*http.Response, error) {
	return m.doFunc(req)
}

func TestComputeMPI(t *testing.T) {
	// Ionstream flex card: $0.0775 in, $0.2325 out, $0.0023 cr
	mpi := ComputeMPI(0.0775, 0.2325, 0.0023, 0.0)
	if mpi < 0.053 || mpi > 0.054 {
		t.Errorf("expected Ionstream flex MPI ~0.0534, got %f", mpi)
	}

	// Sol 6.1 OR list card: $2.00 in, $10.00 out, $0.10 cr -> MPI must equal exactly 2.000
	solMPI := ComputeMPI(2.00, 10.00, 0.10, 0.0)
	if solMPI < 1.999 || solMPI > 2.001 {
		t.Errorf("expected Sol 6.1 OR anchor MPI 2.000, got %f", solMPI)
	}
}

func TestFetchEndpoints(t *testing.T) {
	mockJSON := `{
		"data": {
			"endpoints": [
				{
					"provider_name": "Ionstream",
					"tag": "ionstream/flex",
					"status": 0,
					"uptime_last_30m": 99.8,
					"pricing": {
						"prompt": "0.0000000775",
						"completion": "0.0000002325",
						"input_cache_read": "0.0000000023",
						"discount": 0.5
					}
				},
				{
					"provider_name": "DeepInfra",
					"tag": "deepinfra/fp8/flex",
					"status": 0,
					"uptime_last_30m": 100.0,
					"pricing": {
						"prompt": "0.0000000784",
						"completion": "0.0000002352",
						"input_cache_read": "0.000000002352",
						"discount": 0.51
					}
				}
			]
		}
	}`

	mockClient := &mockHTTPClient{
		doFunc: func(req *http.Request) (*http.Response, error) {
			if !strings.Contains(req.URL.Path, "/endpoints") {
				t.Fatalf("unexpected url path: %s", req.URL.Path)
			}
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(strings.NewReader(mockJSON)),
			}, nil
		},
	}

	endpoints, err := FetchEndpoints(context.Background(), mockClient, "https://openrouter.ai", "deepseek/deepseek-v4.1-flash-1017", "")
	if err != nil {
		t.Fatalf("FetchEndpoints failed: %v", err)
	}

	if len(endpoints) != 2 {
		t.Fatalf("expected 2 endpoints, got %d", len(endpoints))
	}

	// Should be sorted by MPI
	if endpoints[0].Tag != "ionstream/flex" {
		t.Errorf("expected first endpoint ionstream/flex, got %s", endpoints[0].Tag)
	}
	if endpoints[0].PromptMtok < 0.077 || endpoints[0].PromptMtok > 0.078 {
		t.Errorf("unexpected PromptMtok: %f", endpoints[0].PromptMtok)
	}
	if endpoints[0].CacheReadMtok < 0.0022 || endpoints[0].CacheReadMtok > 0.0024 {
		t.Errorf("unexpected CacheReadMtok: %f", endpoints[0].CacheReadMtok)
	}
}

func TestDetectEndpointEvents(t *testing.T) {
	now := time.Now()
	prev := []EndpointInfo{
		{
			Tag:            "ionstream/flex",
			ProviderName:   "Ionstream",
			PromptMtok:     0.0775,
			CompletionMtok: 0.2325,
			CacheReadMtok:  0.0023,
			MPI:            0.0534,
			Status:         0,
		},
		{
			Tag:            "deepinfra/fp8/flex",
			ProviderName:   "DeepInfra",
			PromptMtok:     0.0784,
			CompletionMtok: 0.2352,
			CacheReadMtok:  0.0024,
			MPI:            0.0548,
			Status:         0,
		},
	}

	// Current: ionstream/flex has vanished, deepinfra changed price, stepfun appeared
	curr := []EndpointInfo{
		{
			Tag:            "deepinfra/fp8/flex",
			ProviderName:   "DeepInfra",
			PromptMtok:     0.0980, // price changed!
			CompletionMtok: 0.2940,
			CacheReadMtok:  0.0029,
			MPI:            0.0690,
			Status:         0,
		},
		{
			Tag:            "stepfun/fp8",
			ProviderName:   "StepFun",
			PromptMtok:     0.1050,
			CompletionMtok: 0.4200,
			CacheReadMtok:  0.0021,
			MPI:            0.0690,
			Status:         0,
		},
	}

	events := DetectEndpointEvents("deepseek/deepseek-v4.1-flash-1017", prev, curr, now)

	var vanished, appeared, priceChanged int
	for _, ev := range events {
		switch ev.EventType {
		case "vanished":
			vanished++
			if ev.Tag != "ionstream/flex" {
				t.Errorf("unexpected vanished tag: %s", ev.Tag)
			}
		case "appeared":
			appeared++
			if ev.Tag != "stepfun/fp8" {
				t.Errorf("unexpected appeared tag: %s", ev.Tag)
			}
		case "price_changed":
			priceChanged++
			if ev.Tag != "deepinfra/fp8/flex" {
				t.Errorf("unexpected price_changed tag: %s", ev.Tag)
			}
		}
	}

	if vanished != 1 {
		t.Errorf("expected 1 vanished event, got %d", vanished)
	}
	if appeared != 1 {
		t.Errorf("expected 1 appeared event, got %d", appeared)
	}
	if priceChanged != 1 {
		t.Errorf("expected 1 price_changed event, got %d", priceChanged)
	}
}

func TestSnapshotAndEventsPersistence(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "tokenbadger-endpoints-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	now := time.Now().Truncate(time.Second)
	snap := EndpointsSnapshot{
		Model:         "deepseek/deepseek-v4.1-flash-1017",
		FetchedAt:     now,
		EndpointCount: 1,
		Endpoints: []EndpointInfo{
			{
				Tag:          "stepfun/fp8",
				ProviderName: "StepFun",
				PromptMtok:   0.105,
				MPI:          0.069,
			},
		},
	}

	if err := SaveEndpointsSnapshot(tmpDir, snap); err != nil {
		t.Fatalf("SaveEndpointsSnapshot failed: %v", err)
	}

	loaded, err := LoadEndpointsSnapshot(tmpDir)
	if err != nil {
		t.Fatalf("LoadEndpointsSnapshot failed: %v", err)
	}
	if loaded == nil || len(loaded.Endpoints) != 1 || loaded.Endpoints[0].Tag != "stepfun/fp8" {
		t.Fatalf("loaded snapshot mismatch: %+v", loaded)
	}

	events := []EndpointEvent{
		{
			Timestamp:    now,
			Model:        "deepseek/deepseek-v4.1-flash-1017",
			EventType:    "vanished",
			Tag:          "ionstream/flex",
			ProviderName: "Ionstream",
			Summary:      "Endpoint ionstream/flex (Ionstream) vanished",
		},
	}

	if err := AppendEndpointEvents(tmpDir, events); err != nil {
		t.Fatalf("AppendEndpointEvents failed: %v", err)
	}

	readEvents, err := ReadEndpointEvents(tmpDir, 10)
	if err != nil {
		t.Fatalf("ReadEndpointEvents failed: %v", err)
	}
	if len(readEvents) != 1 || readEvents[0].Tag != "ionstream/flex" {
		t.Fatalf("read events mismatch: %+v", readEvents)
	}

	eventsFile := filepath.Join(tmpDir, "openrouter_endpoint_events.jsonl")
	if _, err := os.Stat(eventsFile); err != nil {
		t.Errorf("expected events file at %s, got error: %v", eventsFile, err)
	}
}
