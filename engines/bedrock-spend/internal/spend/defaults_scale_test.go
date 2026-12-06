package spend

import (
	"fmt"
	"testing"
)

func TestVisitUsageAboveLegacyCeiling(t *testing.T) {
	e, _, _, _ := testEngine(t, 1)
	err := e.transaction(testContext, func(tx sqlRunner) error {
		for i := 0; i < 50001; i++ {
			id := fmt.Sprint(i)
			if _, err := tx.ExecContext(testContext, "INSERT INTO selected_requests(id,event) VALUES(?,?)", id, encode(Event{Agent: "pi"})); err != nil {
				return err
			}
			if _, err := tx.ExecContext(testContext, "INSERT INTO priced_requests(id,stamp,project,agent,model,price,contribution) VALUES(?,0,'','pi','',?,'{}')", id, encode(Price{Status: "excluded"})); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	if err = e.VisitUsage(testContext, UsageQuery{}, func(UsageRow) error { count++; return nil }); err != nil {
		t.Fatal(err)
	}
	if count != 50001 {
		t.Fatal(count)
	}
}
