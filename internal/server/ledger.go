package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

const ledgerTimeout = 5 * time.Second

var ledgerNow = time.Now

// unopenedCodes are the reasons the ledger could not be opened, answered 503.
var unopenedCodes = map[string]bool{
	"ledger-state-unsafe": true, "ledger-schema-newer": true, "ledger-foreign-file": true,
	"ledger-migration-failed": true, "catalog-load-failed": true, "ledger-not-created": true,
	"ledger-unavailable": true,
}

// ledger serves ledger v1; the guards and the GET check already ran in ServeHTTP.
func (h *handler) ledger(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/api/ledger/")
	id, isSession := strings.CutPrefix(name, "sessions/")
	switch {
	case name == "status", name == "coordinators", name == "series", name == "coverage", name == "capabilities":
		isSession = false
	case isSession && id != "" && !strings.Contains(id, "/"):
	default:
		safeError(w, 404, "not-found")
		return
	}
	if name == "capabilities" {
		// The contract of this build; it needs no ledger.
		var body bytes.Buffer
		if wire.ParseStatus(r.URL.Query()) != nil || json.NewEncoder(&body).Encode(wire.Describe()) != nil {
			safeError(w, 400, "unknown-parameter")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body.Bytes())
		return
	}
	reader := h.config.Ledger
	if reader == nil {
		safeError(w, 503, "ledger-unavailable")
		return
	}
	query := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), ledgerTimeout)
	defer cancel()
	var answer any
	var err error
	switch {
	case isSession:
		var q wire.SessionQuery
		if q, err = wire.ParseSession(id, query); err == nil {
			answer, err = reader.Session(ctx, q)
		}
	case name == "status":
		if err = wire.ParseStatus(query); err == nil {
			answer, err = reader.Status(ctx)
		}
	case name == "coordinators":
		var q wire.CoordinatorsQuery
		if q, err = wire.ParseCoordinators(query, ledgerNow()); err == nil {
			answer, err = reader.Coordinators(ctx, q)
		}
	case name == "series":
		var q wire.SeriesQuery
		if _, named := query["timezone"]; !named && h.config.LedgerZone != "" {
			query.Set("timezone", h.config.LedgerZone)
		}
		if q, err = wire.ParseSeries(query, ledgerNow()); err == nil {
			answer, err = reader.Series(ctx, q)
		}
	default:
		var q wire.CoverageQuery
		if q, err = wire.ParseCoverage(query); err == nil {
			answer, err = reader.Coverage(ctx, q)
		}
	}
	if err != nil {
		ledgerError(w, err)
		return
	}
	var body bytes.Buffer
	if json.NewEncoder(&body).Encode(answer) != nil {
		safeError(w, 500, "ledger-read-failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body.Bytes())
}

// ledgerError answers a refusal with its own code and anything else without its text.
func ledgerError(w http.ResponseWriter, err error) {
	var refusal *wire.Error
	if errors.As(err, &refusal) && refusal.Status >= 400 && refusal.Status <= 599 && refusal.Code != "" {
		safeError(w, refusal.Status, refusal.Code)
		return
	}
	if unopenedCodes[err.Error()] {
		safeError(w, 503, err.Error())
		return
	}
	safeError(w, 500, "ledger-read-failed")
}
