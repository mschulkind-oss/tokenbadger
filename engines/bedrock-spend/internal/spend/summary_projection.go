package spend

import (
	"context"
	"fmt"
)

// SummarizeSelected is an integration seam, not a second pricing implementation.
// Callers supply already-selected identities and the engine's existing Prices.
func SummarizeSelected(ctx context.Context, events []Event, prices map[string]Price, coverage bool, undated int64) (Summary, error) {
	summary := emptySummary()
	for i, event := range events {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return Summary{}, err
			}
		}
		price, ok := prices[event.EventID]
		if !ok {
			return Summary{}, fmt.Errorf("selected event price missing")
		}
		contribution, err := contribution(event, price)
		if err != nil {
			return Summary{}, err
		}
		if err = mergeSummary(&summary, contribution, 1); err != nil {
			return Summary{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	return finishSummary(summary, coverage, undated)
}
