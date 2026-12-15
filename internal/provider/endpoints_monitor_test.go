package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestEndpointLogInterruptedTail(t *testing.T) {
	dir := t.TempDir()
	const prefix = `{"model":"old"}` + "\n" + `{"timestamp":`
	if err := os.WriteFile(EventsFilePath(dir), []byte(prefix), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AppendEndpointEvents(dir, []EndpointEvent{{Model: "new"}}); err != nil {
		t.Fatal(err)
	}
	events, err := ReadEndpointEvents(dir, 0)
	if err != nil || len(events) != 2 || events[1].Model != "new" {
		t.Fatalf("events %v, err %v", events, err)
	}
	b, err := os.ReadFile(EventsFilePath(dir))
	if err != nil || !strings.HasPrefix(string(b), prefix+"\n") {
		t.Fatal("lost historical bytes")
	}
}

func TestMissingEndpointsPreservesBaseline(t *testing.T) {
	dir := t.TempDir()
	if err := SaveEndpointsSnapshot(dir, EndpointsSnapshot{Model: DefaultEndpointModel, Endpoints: []EndpointInfo{{Tag: "keep"}}}); err != nil {
		t.Fatal(err)
	}
	client := &mockHTTPClient{doFunc: func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{}}`))}, nil
	}}
	if _, _, err := PollAndRecordEndpoints(context.Background(), client, "", "", "", dir); err == nil {
		t.Fatal("accepted missing endpoint list")
	}
	snap, err := LoadEndpointsSnapshot(dir)
	if err != nil || snap == nil || len(snap.Endpoints) != 1 {
		t.Fatal("baseline lost")
	}
}

func TestDeepSeekMonitorPartialFailure(t *testing.T) {
	dir := t.TempDir()
	client := &mockHTTPClient{doFunc: func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/v1/models/deepseek/deepseek-v4.1-flash-1017/endpoints":
			return nil, fmt.Errorf("offline")
		case "/api/v1/models/deepseek/deepseek-v4.1-flash-1214/endpoints":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"endpoints":[]}}`))}, nil
		default:
			t.Fatalf("unexpected path %s", req.URL.Path)
			return nil, nil
		}
	}}
	if err := PollDeepSeekEndpoints(context.Background(), client, "", "", dir); err == nil {
		t.Fatal("failure not reported")
	}
	if _, err := os.Stat(dir + "/openrouter_endpoints_1214_latest.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(SnapshotFilePath(dir)); !os.IsNotExist(err) {
		t.Fatal("failed model baseline changed")
	}
}

func TestIndependentEndpointBaselines(t *testing.T) {
	dir := t.TempDir()
	const old = "deepseek/deepseek-v4.1-flash-1017"
	const next = "deepseek/deepseek-v4.1-flash-1214"
	price := 1
	client := &mockHTTPClient{doFunc: func(req *http.Request) (*http.Response, error) {
		body := fmt.Sprintf(`{"data":{"endpoints":[{"tag":"same","provider_name":"same","pricing":{"prompt":"0.00000%d"}}]}}`, price)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	}}
	for _, price = range []int{1, 2, 2} {
		for _, model := range []string{old, next} {
			if _, _, err := PollAndRecordEndpoints(context.Background(), client, "", model, "", dir); err != nil {
				t.Fatal(err)
			}
		}
	}
	events, err := ReadEndpointEvents(dir, 0)
	if err != nil || len(events) != 2 || events[0].Model != old || events[1].Model != next || events[1].EventType != "price_changed" {
		t.Fatalf("events %v, err %v", events, err)
	}
	snap, err := LoadEndpointsSnapshot(dir)
	if err != nil || snap == nil || snap.Model != old {
		t.Fatalf("legacy snapshot %v %v", snap, err)
	}
}
