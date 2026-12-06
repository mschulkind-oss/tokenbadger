package server

import (
	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"net/http/httptest"
	"testing"
	"time"
)

func TestQuotaRoutesAreCachedAndGuarded(t *testing.T) {
	calls := 0
	read := func() []byte { calls++; return []byte(`{"fixture":true}`) }
	h := Handler(NewHub(activity.Empty(time.Now())), Config{Hosts: []string{"localhost:8310"}, QuotaSnapshot: read, QuotaHistory: read})
	for _, path := range []string{"/api/quota", "/api/quota/history"} {
		for _, tc := range []struct {
			method, host string
			status       int
		}{{"GET", "localhost:8310", 200}, {"POST", "localhost:8310", 405}, {"GET", "evil:8310", 403}} {
			before := calls
			r := httptest.NewRequest(tc.method, path, nil)
			r.Host = tc.host
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(w.Code, w.Header())
			}
			if tc.status != 200 && calls != before {
				t.Fatal("denied request read cache")
			}
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}
