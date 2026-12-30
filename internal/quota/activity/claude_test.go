package activity

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type countBody struct {
	reader io.Reader
	reads  int
	closed bool
}

func (b *countBody) Read(p []byte) (int, error) { b.reads++; return b.reader.Read(p) }
func (b *countBody) Close() error               { b.closed = true; return nil }

func TestClaudeHTTPIsFixedReadOnlyAndNeverReadsErrorBody(t *testing.T) {
	client := newClaudeClient(15 * time.Second)
	transport := client.Transport.(*http.Transport)
	if transport.Proxy != nil {
		t.Fatal("environment proxy enabled")
	}
	if transport.TLSClientConfig == nil || transport.TLSClientConfig.InsecureSkipVerify || transport.TLSClientConfig.MinVersion < 0x0303 {
		t.Fatal("TLS verification is not enforced")
	}
	if client.Timeout != 15*time.Second || client.CheckRedirect == nil {
		t.Fatal("timeout/redirect policy missing")
	}
	body := &countBody{reader: strings.NewReader("error body with private provider data")}
	calls := 0
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.String() != claudeEndpoint {
			t.Errorf("request destination/method %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-access-token" {
			t.Errorf("authorization header missing")
		}
		if r.Header.Get("anthropic-beta") != "oauth-2025-04-20" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("quota headers missing")
		}
		return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"120"}}, Body: body, Request: r}, nil
	})
	got, err := doClaude(context.Background(), "synthetic-access-token", time.Now(), client)
	if err != nil {
		t.Fatal(err)
	}
	if got.status != 429 || got.retryAfter == nil || *got.retryAfter != 120 {
		t.Fatalf("response metadata %+v", got)
	}
	if body.reads != 0 || !body.closed {
		t.Fatalf("error response body read=%d closed=%v", body.reads, body.closed)
	}
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestClaudeHTTPRefusesRedirectAndBoundsSuccessBody(t *testing.T) {
	client := newClaudeClient(15 * time.Second)
	calls := 0
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://example.invalid/"}}, Body: io.NopCloser(strings.NewReader("redirect")), Request: r}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"five_hour":{"utilization":1}}` + strings.Repeat(" ", maxProviderBody))), Request: r}, nil
	})
	resp, err := doClaude(context.Background(), "synthetic-access-token", time.Now(), client)
	if err != nil {
		t.Fatal(err)
	}
	if resp.status != 302 || calls != 1 {
		t.Fatalf("redirect followed: status=%d calls=%d", resp.status, calls)
	}
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"five_hour":{"utilization":1}}` + strings.Repeat(" ", maxProviderBody))), Request: r}, nil
	})
	_, err = doClaude(context.Background(), "synthetic-access-token", time.Now(), client)
	if err != errInvalidProviderResponse {
		t.Fatalf("oversized response error=%v", err)
	}
}

func TestFetchClaudeUsagePreservesIgnoredKeysAndShape(t *testing.T) {
	client := newClaudeClient(15 * time.Second)
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"five_hour":{"utilization":25},"fable_extra":{"utilization":10},"unknown_scalar":"hi"}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	resp, err := FetchClaudeUsage(context.Background(), claudeEndpoint, "synthetic-access-token", time.Now(), client)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.IgnoredKeys) != 1 || resp.IgnoredKeys[0] != "unknown_scalar" || resp.IgnoredKeysOmitted != 0 {
		t.Fatalf("ignored keys=%v omitted=%d", resp.IgnoredKeys, resp.IgnoredKeysOmitted)
	}
	if resp.IgnoredShape["unknown_scalar"] != "string" || resp.IgnoredShapeOmitted != 0 {
		t.Fatalf("ignored shape=%v omitted=%d", resp.IgnoredShape, resp.IgnoredShapeOmitted)
	}
	pr := providerResponseFromClaude(resp)
	if len(pr.result.ignoredKeys) != 1 || pr.result.ignoredKeys[0] != "unknown_scalar" {
		t.Fatalf("providerResult ignoredKeys=%v", pr.result.ignoredKeys)
	}
	if pr.result.ignoredShape["unknown_scalar"] != "string" {
		t.Fatalf("providerResult ignoredShape=%v", pr.result.ignoredShape)
	}
}
