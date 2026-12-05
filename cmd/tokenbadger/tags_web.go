// GET /api/v1/tags: the read API over the append-only tag store. The web
// tier is read-only by design (securityHeaders rejects every non-GET), so
// there is no HTTP write path; `tokenbadger tags add` is the write path.
package main

import (
	"encoding/json"
	"net/http"

	"github.com/mschulkind-oss/tokenbadger/internal/tags"
)

func registerTagsRoutes(mux *http.ServeMux, tagsPath string) {
	mux.HandleFunc("/api/v1/tags", func(w http.ResponseWriter, r *http.Request) {
		records, warnings, err := tags.Load(tagsPath)
		if err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"tag_store_unreadable"}`))
			return
		}
		env := tagsEnvelope(tags.Current(records), warnings)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(env)
	})
}
