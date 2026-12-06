package activitycli

import (
	"context"
	"errors"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/diagnostics"
)

func TestIntegrationDeadlineIsProgressNotFailure(t *testing.T) {
	if diagnostics.ErrorEvent("", context.DeadlineExceeded).ErrorClass != "deadline-exceeded" || diagnostics.ErrorEvent("", context.Canceled).ErrorClass != "canceled" {
		t.Fatal("budget cancellation is not source failure")
	}
	if diagnostics.ErrorEvent("", errors.New("storage unavailable")).ErrorClass != "operation-failed" {
		t.Fatal("real failure hidden")
	}
}
