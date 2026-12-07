package activitycli

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/project"
	usage "github.com/mschulkind-oss/tokenbadger/internal/ledger/usagev1"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

const codeProjectionFailed = "usage-projection-failed"

// usageLedger hands out the open ledger reader or a 503 *wire.Error.
type usageLedger interface {
	concrete(ctx context.Context) (*ledger.Reader, error)
}

// unavailableUsage is the v1 answer when the ledger cannot be read: never an empty success.
func unavailableUsage(code string) []byte {
	s := usage.Initial("live", "unavailable")
	s.PricingScope = project.PricingScope
	s.Diagnostics = []usage.Diagnostic{{Code: code, Count: 1}}
	b, _ := json.Marshal(s)
	return b
}

// ledgerUsageJSON answers /api/usage from the ledger projection on every call; the projection caches by generation.
func ledgerUsageJSON(src usageLedger, loc *time.Location, now func() time.Time) func() []byte {
	return func() []byte {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		r, err := src.concrete(ctx)
		if err != nil {
			var we *wire.Error
			if errors.As(err, &we) && we.Status == 503 && we.Code != "" {
				return unavailableUsage(we.Code)
			}
			return unavailableUsage(codeProjectionFailed)
		}
		s, err := project.Snapshot(ctx, r, now(), loc)
		if err != nil {
			return unavailableUsage(codeProjectionFailed)
		}
		b, err := json.Marshal(s)
		if err != nil {
			return unavailableUsage(codeProjectionFailed)
		}
		return b
	}
}

// demoUsageJSON is the labeled synthetic sample; it reads no ledger and starts no work.
func demoUsageJSON(now time.Time) func() []byte {
	b, _ := json.Marshal(usage.Demo(now))
	return func() []byte { return append([]byte(nil), b...) }
}
