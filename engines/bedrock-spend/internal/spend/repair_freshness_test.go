package spend

import "testing"

func TestRepairCompletedUnreadableNotFresh(t *testing.T) {
	t.Setenv("SPEND_FAILURE_TEST_MODE", "completed")
	TestRepairFailedSourceFairnessAndFreshness(t)
}
