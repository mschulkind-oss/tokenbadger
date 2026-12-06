package usage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
)

func TestDefaultColdUpdateHasLongerBudgetThanIncrementalUpdates(t *testing.T) {
	budget := make(chan time.Duration, 1)
	service := start(context.Background(), roots(), Options{}, func(ctx context.Context, _ string, _ bridge.Options) (engine, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			budget <- 0
		} else {
			budget <- time.Until(deadline)
		}
		return nil, errors.New("synthetic open failure")
	})
	defer service.Close()
	select {
	case remaining := <-budget:
		if remaining < time.Minute {
			t.Fatalf("cold historical scan has only %s; real configured history exceeded steady-update deadline", remaining)
		}
	case <-time.After(time.Second):
		t.Fatal("cold update did not start")
	}
}
