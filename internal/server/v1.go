package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// Capabilities describes the server's mode, profiles, enabled planes, build
// info, and lightweight freshness summary without opening heavy stores.
type Capabilities struct {
	Mode           string                `json:"mode"`
	DefaultProfile string                `json:"default_profile"`
	Profiles       []ProfileCapability   `json:"profiles"`
	Planes         CapabilitiesPlanes    `json:"planes"`
	Build          buildinfo.Info        `json:"build"`
	Freshness      CapabilitiesFreshness `json:"freshness"`
}

// ProfileCapability is a path-free profile summary safe for the wire.
type ProfileCapability struct {
	Name     string `json:"name"`
	Default  bool   `json:"default"`
	Exists   bool   `json:"exists"`
	Timezone string `json:"timezone,omitempty"`
}

// PlaneCapability reports whether a dashboard plane is available.
type PlaneCapability struct {
	Enabled     bool   `json:"enabled"`
	Unavailable string `json:"unavailable,omitempty"`
}

// CapabilitiesPlanes lists availability for each major data plane.
type CapabilitiesPlanes struct {
	Activity  PlaneCapability `json:"activity"`
	Ledger    PlaneCapability `json:"ledger"`
	Quota     PlaneCapability `json:"quota"`
	Analytics PlaneCapability `json:"analytics"`
}

// CapabilitiesFreshness summarizes last-observed timestamps without opening
// heavy stores.
type CapabilitiesFreshness struct {
	AsOf       *time.Time `json:"as_of,omitempty"`
	ActivityAt *time.Time `json:"activity_at,omitempty"`
	QuotaAt    *time.Time `json:"quota_at,omitempty"`
	LedgerAt   *time.Time `json:"ledger_at,omitempty"`
}

func (h *handler) isOffline() bool {
	return h.config.Offline || strings.EqualFold(h.config.Mode, "offline")
}

func (h *handler) mode() string {
	if h.isOffline() {
		return "offline"
	}
	return "live"
}

func (h *handler) queryTimeout() time.Duration {
	if h.config.QueryTimeout > 0 {
		return h.config.QueryTimeout
	}
	return ledgerTimeout
}

func (h *handler) defaultProfile() string {
	if h.config.DefaultProfile != "" {
		return h.config.DefaultProfile
	}
	return "default"
}

func (h *handler) v1(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/v1/capabilities":
		h.v1Capabilities(w, r)
	case "/api/v1/today":
		h.v1Today(w, r)
	case "/api/v1/events":
		h.eventsStream(w, r, true)
	case "/api/v1/activity/snapshot":
		h.v1ActivitySnapshot(w, r)
	case "/api/v1/quota":
		h.v1Quota(w, r, false)
	case "/api/v1/quota/history":
		h.v1Quota(w, r, true)
	case "/api/v1/health":
		h.v1Health(w, r)
	default:
		if isAnalyticsV1Route(r.URL.Path) {
			h.v1Analytics(w, r)
			return
		}
		safeError(w, http.StatusNotFound, "not-found")
	}
}

func isAnalyticsV1Route(p string) bool {
	switch p {
	case "/api/v1/brief",
		"/api/v1/projects/summary",
		"/api/v1/models",
		"/api/v1/cache",
		"/api/v1/sessions",
		"/api/v1/costs/price",
		"/api/v1/tags",
		"/api/v1/system/doctor",
		"/api/v1/quota/current",
		"/api/v1/quota/edges",
		"/api/v1/quota/correlate",
		"/api/v1/quota/analysis",
		"/api/v1/quota/cache-lifetimes",
		"/api/v1/quota/sources":
		return true
	}
	if strings.HasPrefix(p, "/api/v1/coordination/") && len(p) > len("/api/v1/coordination/") {
		return true
	}
	if strings.HasPrefix(p, "/api/v1/sessions/") && len(p) > len("/api/v1/sessions/") {
		return true
	}
	if strings.HasPrefix(p, "/api/v1/explore/") && len(p) > len("/api/v1/explore/") {
		return true
	}
	if strings.HasPrefix(p, "/api/v1/performance/") && len(p) > len("/api/v1/performance/") {
		return true
	}
	return false
}

func (h *handler) v1Capabilities(w http.ResponseWriter, r *http.Request) {
	now := ledgerNow().UTC()
	var infos []config.ProfileInfo
	var profilesErr error
	if h.config.Profiles != nil {
		infos, profilesErr = h.config.Profiles()
	} else {
		infos, profilesErr = config.ListProfiles()
	}
	var warnings []serve.Warning
	partial := false
	if profilesErr != nil {
		partial = true
		warnings = append(warnings, serve.Warning{
			Code:   "profiles-unavailable",
			Source: "config",
			Count:  1,
		})
	}
	profiles := make([]ProfileCapability, 0, len(infos))
	for _, info := range infos {
		name := info.Name
		if name == "" && info.Default {
			name = "default"
		}
		profiles = append(profiles, ProfileCapability{
			Name:     name,
			Default:  info.Default,
			Exists:   info.Exists,
			Timezone: info.Timezone,
		})
	}
	planes := CapabilitiesPlanes{
		Activity:  PlaneCapability{Enabled: !h.isOffline()},
		Ledger:    PlaneCapability{Enabled: h.config.Ledger != nil},
		Quota:     PlaneCapability{Enabled: h.config.QuotaSnapshot != nil},
		Analytics: PlaneCapability{Enabled: h.config.AnalyticsHandler != nil},
	}
	if !planes.Activity.Enabled {
		planes.Activity.Unavailable = "offline"
	}
	if !planes.Ledger.Enabled {
		planes.Ledger.Unavailable = "missing_ledger"
	}
	if !planes.Quota.Enabled {
		planes.Quota.Unavailable = "disabled"
	}
	if !planes.Analytics.Enabled {
		planes.Analytics.Unavailable = "disabled"
	}

	var freshness CapabilitiesFreshness
	if h.config.Freshness != nil {
		freshness = h.config.Freshness()
	} else {
		freshness = h.defaultFreshness(now)
	}

	caps := Capabilities{
		Mode:           h.mode(),
		DefaultProfile: h.defaultProfile(),
		Profiles:       profiles,
		Planes:         planes,
		Build:          buildinfo.Read(),
		Freshness:      freshness,
	}
	profile := r.URL.Query().Get("profile")
	if profile == "" {
		profile = h.defaultProfile()
	}
	writeEnvelope(w, serve.Build(caps, serve.Params{
		Warnings: warnings,
		Partial:  partial,
		AsOf:     now,
		Profile:  profile,
		Grain:    "capabilities",
		N:        len(profiles),
		NUnit:    "profiles",
	}))
}

func (h *handler) defaultFreshness(now time.Time) CapabilitiesFreshness {
	f := CapabilitiesFreshness{AsOf: &now}
	raw := h.hub.Current().JSON
	if len(raw) > 0 {
		var meta struct {
			GeneratedAt *time.Time `json:"generatedAt"`
		}
		if json.Unmarshal(raw, &meta) == nil && meta.GeneratedAt != nil && !meta.GeneratedAt.IsZero() {
			t := meta.GeneratedAt.UTC()
			f.ActivityAt = &t
		}
	}
	return f
}

func (h *handler) v1Health(w http.ResponseWriter, r *http.Request) {
	now := ledgerNow().UTC()
	payload := struct {
		Status string         `json:"status"`
		Mode   string         `json:"mode"`
		Build  buildinfo.Info `json:"build"`
	}{
		Status: "ok",
		Mode:   h.mode(),
		Build:  buildinfo.Read(),
	}
	writeEnvelope(w, serve.Build(payload, serve.Params{
		AsOf:    now,
		Profile: h.requestProfile(r),
		Grain:   "health",
	}))
}

func (h *handler) v1ActivitySnapshot(w http.ResponseWriter, r *http.Request) {
	now := ledgerNow().UTC()
	raw := h.hub.Current().JSON
	asOf := now
	var meta struct {
		GeneratedAt *time.Time `json:"generatedAt"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &meta) == nil && meta.GeneratedAt != nil && !meta.GeneratedAt.IsZero() {
		asOf = meta.GeneratedAt.UTC()
	}
	var payload any
	if len(bytes.TrimSpace(raw)) > 0 && json.Valid(raw) {
		payload = json.RawMessage(raw)
	} else {
		empty := activity.Empty(now)
		empty.Mode = h.mode()
		payload = empty
	}
	writeEnvelope(w, serve.Build(payload, serve.Params{
		AsOf:    asOf,
		Profile: h.requestProfile(r),
		Grain:   "live",
		Partial: h.isOffline(),
	}))
}

func (h *handler) v1Quota(w http.ResponseWriter, r *http.Request, history bool) {
	now := ledgerNow().UTC()
	read := h.config.QuotaSnapshot
	if history {
		read = h.config.QuotaHistory
	}
	var payload any
	if read != nil {
		raw := read()
		if len(bytes.TrimSpace(raw)) > 0 && json.Valid(raw) {
			payload = json.RawMessage(raw)
		} else {
			payload = quota.Initial(h.mode(), "unavailable")
		}
	} else {
		payload = quota.Initial(h.mode(), "disabled")
	}
	writeEnvelope(w, serve.Build(payload, serve.Params{
		AsOf:    now,
		Profile: h.requestProfile(r),
		Grain:   "observed",
	}))
}

func (h *handler) requestProfile(r *http.Request) string {
	if p := r.URL.Query().Get("profile"); p != "" {
		return p
	}
	return h.defaultProfile()
}

func writeEnvelope(w http.ResponseWriter, env serve.Envelope) {
	var buf bytes.Buffer
	if json.NewEncoder(&buf).Encode(env) != nil {
		safeError(w, http.StatusInternalServerError, "encode-failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(buf.Bytes())
}

func (h *handler) v1Analytics(w http.ResponseWriter, r *http.Request) {
	if h.config.AnalyticsHandler == nil {
		safeError(w, http.StatusServiceUnavailable, "analytics-unavailable")
		return
	}
	// Validate canonical scope params if present without breaking route-specific params.
	q := r.URL.Query()
	if len(q["repo"]) == 0 && len(q["project"]) > 0 {
		q["repo"] = q["project"]
	}
	if _, err := uistate.ParseQuery(q); err != nil {
		safeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), h.queryTimeout())
	defer cancel()

	tw := &timeoutWriter{header: make(http.Header)}
	done := make(chan struct{})
	panicChan := make(chan any, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				panicChan <- p
			}
			close(done)
		}()
		h.config.AnalyticsHandler.ServeHTTP(tw, r.WithContext(ctx))
	}()

	select {
	case <-done:
		select {
		case p := <-panicChan:
			panic(p)
		default:
		}
		tw.mu.Lock()
		timedOut := tw.timedOut
		wrote := tw.wroteHeader || tw.buf.Len() > 0
		tw.mu.Unlock()
		if !wrote && ctx.Err() == context.DeadlineExceeded {
			safeError(w, http.StatusGatewayTimeout, "query-timeout")
			return
		}
		if timedOut {
			return
		}
		tw.writeTo(w)
	case <-ctx.Done():
		tw.mu.Lock()
		tw.timedOut = true
		tw.mu.Unlock()
		if r.Context().Err() != nil {
			return
		}
		safeError(w, http.StatusGatewayTimeout, "query-timeout")
	}
}

type timeoutWriter struct {
	mu          sync.Mutex
	header      http.Header
	buf         bytes.Buffer
	status      int
	wroteHeader bool
	timedOut    bool
}

func (tw *timeoutWriter) Header() http.Header {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	return tw.header
}

func (tw *timeoutWriter) WriteHeader(status int) {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.timedOut || tw.wroteHeader {
		return
	}
	tw.status = status
	tw.wroteHeader = true
}

func (tw *timeoutWriter) Write(p []byte) (int, error) {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.timedOut {
		return len(p), nil
	}
	if !tw.wroteHeader {
		tw.status = http.StatusOK
		tw.wroteHeader = true
	}
	return tw.buf.Write(p)
}

func (tw *timeoutWriter) writeTo(w http.ResponseWriter) {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	dst := w.Header()
	for k, vals := range tw.header {
		dst[k] = append([]string(nil), vals...)
	}
	status := tw.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(tw.buf.Bytes())
}
