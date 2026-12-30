package wire

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 11, 16, 15, 4, 5, 123_000_000, time.UTC)

func code(err error) string {
	var e *Error
	if errors.As(err, &e) && e.Status == 400 {
		return e.Code
	}
	if err != nil {
		return "other:" + err.Error()
	}
	return ""
}

func vals(s string) url.Values {
	v, err := url.ParseQuery(s)
	if err != nil {
		panic(err)
	}
	return v
}

func TestParseStatus(t *testing.T) {
	if err := ParseStatus(nil); err != nil {
		t.Fatal(err)
	}
	if got := code(ParseStatus(vals("x=1"))); got != "unknown-parameter" {
		t.Fatal(got)
	}
}

func TestParseCoordinators(t *testing.T) {
	q, err := ParseCoordinators(nil, now)
	if err != nil || q.Source != "default" || !q.To.Equal(now) || !q.From.Equal(now.Add(-24*time.Hour)) || q.Workspace != "" {
		t.Fatal(q, err)
	}
	q, err = ParseCoordinators(vals("from=2026-11-15T00:00:00Z&to=2026-11-16T00:00:00-05:00&workspace=/a"), now)
	if err != nil || q.Source != "explicit" || q.Workspace != "/a" || !q.To.Equal(time.Date(2026, 11, 16, 5, 0, 0, 0, time.UTC)) {
		t.Fatal(q, err)
	}
	tests := []struct{ query, want string }{
		{"bogus=1", "unknown-parameter"},
		{"harness=pi", "unknown-parameter"},
		{"from=2026-11-15T00:00:00Z&from=2026-11-15T01:00:00Z", "repeated-parameter"},
		{"workspace=a&workspace=b", "repeated-parameter"},
		{"from=yesterday", "invalid-time"},
		{"to=2026-11-16", "invalid-time"},
		{"from=2026-11-16T00:00:00Z&to=2026-11-16T00:00:00Z", "invalid-range"},
		{"from=2026-11-17T00:00:00Z&to=2026-11-16T00:00:00Z", "invalid-range"},
		{"from=2026-11-17T00:00:00Z", "invalid-range"},
	}
	for _, tt := range tests {
		if _, err := ParseCoordinators(vals(tt.query), now); code(err) != tt.want {
			t.Errorf("%q: got %q, want %q", tt.query, code(err), tt.want)
		}
	}
}

func TestParseSession(t *testing.T) {
	q, err := ParseSession("abc.DEF:1-2_", nil)
	if err != nil {
		t.Fatal(err)
	}
	q, err = ParseSession("0f3c9a52-1d2e", vals("harness=pi&from=2026-11-16T11:20:00.500Z&sinceModel=m&repriceAs=n"))
	if err != nil || q.Harness != "pi" || q.From == nil || q.To != nil || q.SinceModel != "m" || q.RepriceAs != "n" || q.Session != "0f3c9a52-1d2e" {
		t.Fatal(q, err)
	}
	q, err = ParseSession("agy-session-1", vals("harness=antigravity"))
	if err != nil || q.Harness != "antigravity" || q.Session != "agy-session-1" {
		t.Fatalf("antigravity ParseSession = %+v, err = %v", q, err)
	}
	if q, err = ParseSession("x", nil); err != nil || q.Harness != "" || q.From != nil || q.To != nil {
		t.Fatal(q, err)
	}
	tests := []struct{ id, query, want string }{
		{"", "", "invalid-session-id"},
		{strings.Repeat("a", 129), "", "invalid-session-id"},
		{"a/b", "", "invalid-session-id"},
		{"a b", "", "invalid-session-id"},
		{"x", "harness=codex", "invalid-harness"},
		{"x", "harness=", "invalid-harness"},
		{"x", "bucket=day", "unknown-parameter"},
		{"x", "harness=pi&harness=claude", "repeated-parameter"},
		{"x", "from=nope", "invalid-time"},
		{"x", "from=2026-11-16T00:00:00Z&to=2026-11-15T00:00:00Z", "invalid-range"},
	}
	for _, tt := range tests {
		if _, err := ParseSession(tt.id, vals(tt.query)); code(err) != tt.want {
			t.Errorf("%q %q: got %q, want %q", tt.id, tt.query, code(err), tt.want)
		}
	}
	if _, err := ParseSession(strings.Repeat("a", 128), nil); err != nil {
		t.Fatal(err)
	}
}

func TestParseSeriesDefaults(t *testing.T) {
	q, err := ParseSeries(nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if q.Bucket != "hour" || q.GroupBy != "model" || q.ZoneName != "America/New_York" || q.Zone.String() != "America/New_York" {
		t.Fatal(q)
	}
	// 15:04:05 -> 24h ending now, widened to whole hours.
	if want := time.Date(2026, 11, 15, 15, 0, 0, 0, time.UTC); !q.From.Equal(want) {
		t.Fatal(q.From)
	}
	if want := time.Date(2026, 11, 16, 16, 0, 0, 0, time.UTC); !q.To.Equal(want) {
		t.Fatal(q.To)
	}
}

func TestParseSeriesAlignsInZone(t *testing.T) {
	q, err := ParseSeries(vals("bucket=day&from=2026-11-16T03:00:00Z&to=2026-11-17T12:00:00Z"), now)
	if err != nil {
		t.Fatal(err)
	}
	// New York is UTC-5 on these dates, so local midnight is 05:00Z.
	if !q.From.Equal(time.Date(2026, 11, 15, 5, 0, 0, 0, time.UTC)) || !q.To.Equal(time.Date(2026, 11, 18, 5, 0, 0, 0, time.UTC)) {
		t.Fatal(q.From, q.To)
	}
	q, err = ParseSeries(vals("from=2026-11-16T05:00:00Z&to=2026-11-16T07:00:00Z&timezone=UTC&groupBy=role&workspace=/w"), now)
	if err != nil || !q.To.Equal(time.Date(2026, 11, 16, 7, 0, 0, 0, time.UTC)) || q.GroupBy != "role" || q.Workspace != "/w" || q.ZoneName != "UTC" {
		t.Fatal(q, err)
	}
}

func TestParseSeriesBucketLimit(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	query := func(hours int) string {
		return "timezone=UTC&from=" + start.Format(time.RFC3339) + "&to=" + start.Add(time.Duration(hours)*time.Hour).Format(time.RFC3339)
	}
	if _, err := ParseSeries(vals(query(MaxBuckets)), now); err != nil {
		t.Fatalf("400 buckets refused: %v", err)
	}
	if _, err := ParseSeries(vals(query(MaxBuckets+1)), now); code(err) != "too-many-buckets" {
		t.Fatalf("401 buckets: %v", err)
	}
	// A partial last bucket counts as a bucket.
	if _, err := ParseSeries(vals("timezone=UTC&from="+start.Format(time.RFC3339)+"&to="+start.Add(400*time.Hour+time.Minute).Format(time.RFC3339)), now); code(err) != "too-many-buckets" {
		t.Fatal(err)
	}
	if _, err := ParseSeries(vals("bucket=day&timezone=UTC&from=2026-01-01T00:00:00Z&to=2027-02-06T00:00:00Z"), now); code(err) != "too-many-buckets" {
		t.Fatal(err)
	}
	if _, err := ParseSeries(vals("bucket=day&timezone=UTC&from=2026-01-01T00:00:00Z&to=2027-02-05T00:00:00Z"), now); err != nil {
		t.Fatal(err)
	}
}

func TestParseSeriesRefusals(t *testing.T) {
	tests := []struct{ query, want string }{
		{"bucket=week", "invalid-bucket"},
		{"bucket=", "invalid-bucket"},
		{"bucket=5m", "invalid-bucket"},
		{"groupBy=color", "invalid-group"},
		{"groupBy=", "invalid-group"},
		{"groupBy=model,model", "invalid-group"},
		{"groupBy=model,workspace,role,harness", "invalid-group"},
		{"layout=rows", "invalid-layout"},
		{"layout=columns&columns=cost", "invalid-columns"},
		{"layout=columns&columns=", "invalid-columns"},
		{"layout=columns&columns=output,output", "invalid-columns"},
		{"columns=output", "invalid-columns"},
		{"timezone=Mars/Base", "invalid-timezone"},
		{"timezone=", "invalid-timezone"},
		{"timezone=Local", "invalid-timezone"},
		{"bogus=1", "unknown-parameter"},
		{"bucket=day&bucket=hour", "repeated-parameter"},
		{"from=x", "invalid-time"},
		{"from=2026-11-16T01:00:00Z&to=2026-11-16T00:00:00Z", "invalid-range"},
	}
	for _, tt := range tests {
		if _, err := ParseSeries(vals(tt.query), now); code(err) != tt.want {
			t.Errorf("%q: got %q, want %q", tt.query, code(err), tt.want)
		}
	}
}

func TestParseCoverage(t *testing.T) {
	q, err := ParseCoverage(nil)
	if err != nil || q.From != nil || q.To != nil || q.Workspace != "" {
		t.Fatal(q, err)
	}
	q, err = ParseCoverage(vals("from=2026-11-15T00:00:00Z&workspace=/a"))
	if err != nil || q.From == nil || q.To != nil || q.Workspace != "/a" {
		t.Fatal(q, err)
	}
	tests := []struct{ query, want string }{
		{"x=1", "unknown-parameter"},
		{"to=2026-11-15T00:00:00Z&to=2026-11-15T00:00:00Z", "repeated-parameter"},
		{"to=bad", "invalid-time"},
		{"from=2026-11-16T00:00:00Z&to=2026-11-15T00:00:00Z", "invalid-range"},
	}
	for _, tt := range tests {
		if _, err := ParseCoverage(vals(tt.query)); code(err) != tt.want {
			t.Errorf("%q: got %q, want %q", tt.query, code(err), tt.want)
		}
	}
}

func TestParseSeriesShortBucketsGroupsAndLayout(t *testing.T) {
	// 15:04:05 falls in the 15:00 five-minute bucket; the range is widened outward to whole buckets.
	q, err := ParseSeries(vals("bucket=5min&from=2026-11-16T14:02:00Z&groupBy=model,channel&layout=columns"), now)
	if err != nil {
		t.Fatal(err)
	}
	if !q.From.Equal(time.Date(2026, 11, 16, 14, 0, 0, 0, time.UTC)) || !q.To.Equal(time.Date(2026, 11, 16, 15, 5, 0, 0, time.UTC)) {
		t.Fatal(q.From, q.To)
	}
	if q.Bucket != "5min" || q.GroupBy != "model,channel" || q.Layout != "columns" {
		t.Fatal(q)
	}
	if q, err = ParseSeries(nil, now); err != nil || q.Layout != "objects" {
		t.Fatal(q, err)
	}
	for bucket, minutes := range map[string]int{"minute": 1, "5min": 5, "15min": 15} {
		start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		query := func(n int) string {
			return "bucket=" + bucket + "&timezone=UTC&from=" + start.Format(time.RFC3339) + "&to=" +
				start.Add(time.Duration(n*minutes)*time.Minute).Format(time.RFC3339)
		}
		if _, err := ParseSeries(vals(query(MaxBuckets)), now); err != nil {
			t.Errorf("%s: 400 buckets refused: %v", bucket, err)
		}
		if _, err := ParseSeries(vals(query(MaxBuckets+1)), now); code(err) != "too-many-buckets" {
			t.Errorf("%s: 401 buckets: %v", bucket, err)
		}
	}
	q, err = ParseSeries(vals("groupBy=none&model=m1&harness=pi&role=worker&channel=subscription:github-copilot&workspace=/w"), now)
	if err != nil || q.GroupBy != "none" || q.Model != "m1" || q.Harness != "pi" || q.Role != "worker" ||
		q.Channel != "subscription:github-copilot" || q.Workspace != "/w" {
		t.Fatal(q, err)
	}
	if dims, ok := SplitGroupBy("none"); !ok || dims == nil || len(dims) != 0 {
		t.Fatal(dims, ok)
	}
	if _, err := ParseSeries(vals("groupBy=none,model"), now); code(err) != "invalid-group" {
		t.Fatal(err)
	}
	for _, g := range []string{"harness", "channel", "workspace,harness,channel"} {
		if _, err := ParseSeries(vals("groupBy="+g), now); err != nil {
			t.Errorf("groupBy=%s: %v", g, err)
		}
	}
}

func TestParseSeriesKeepsTheRequestedInstantsAndColumns(t *testing.T) {
	q, err := ParseSeries(vals("bucket=minute&timezone=UTC&from=2026-11-16T09:01:30Z&to=2026-11-16T12:02:10Z&layout=columns&columns=knownCostUSD,unpriced"), now)
	if err != nil {
		t.Fatal(err)
	}
	if !q.From.Equal(time.Date(2026, 11, 16, 9, 1, 0, 0, time.UTC)) || !q.To.Equal(time.Date(2026, 11, 16, 12, 3, 0, 0, time.UTC)) {
		t.Fatal(q.From, q.To)
	}
	if !q.Asked || !q.RequestedFrom.Equal(time.Date(2026, 11, 16, 9, 1, 30, 0, time.UTC)) ||
		!q.RequestedTo.Equal(time.Date(2026, 11, 16, 12, 2, 10, 0, time.UTC)) || len(q.Columns) != 2 || q.Columns[1] != "unpriced" {
		t.Fatal(q)
	}
	if q, err = ParseSeries(nil, now); err != nil || !q.Asked || q.RequestedFrom != nil || q.RequestedTo != nil || q.Columns != nil {
		t.Fatal(q, err)
	}
}

func TestDescribeMatchesTheContract(t *testing.T) {
	c := Describe().Series
	if c.Limits != (SeriesLimits{Buckets: 400, Values: 60000, GroupDimensions: 3}) || !c.ColumnsOmitAllZero || c.GroupNone != "none" ||
		c.Decimal.MaxFractionDigits != 12 || len(c.Columns) != len(ColumnNames) {
		t.Fatalf("%+v", c)
	}
	// Every column the layout can emit is described, under the name it is encoded with.
	var encoded map[string]any
	all := SeriesColumns{Responses: []int64{1}, Input: []int64{1}, Output: []int64{1}, CacheRead: []int64{1}, CacheWrite: []int64{1},
		KnownCostUSD: []string{"1"}, Unpriced: []int64{1}, SubscriptionResponses: []int64{1}, SubscriptionInput: []int64{1},
		SubscriptionOutput: []int64{1}, SubscriptionCacheRead: []int64{1}, SubscriptionCacheWrite: []int64{1},
		SubscriptionKnownCostUSD: []string{"1"}, SubscriptionUnpriced: []int64{1}, SubscriptionFiveHourPercent: []float64{1},
		SubscriptionFiveHourUnweighted: []int64{1}, SubscriptionWeeklyPercent: []float64{1}, SubscriptionWeeklyUnweighted: []int64{1},
		SubscriptionPlanListUSD: []string{"1"}, SubscriptionPlanUnpriced: []int64{1},
		BilledCostUSD: []string{"1"}, BilledUnpriced: []int64{1}}
	b, _ := json.Marshal(all)
	if err := json.Unmarshal(b, &encoded); err != nil || len(encoded) != len(ColumnNames) {
		t.Fatal(err, encoded)
	}
	for name := range encoded {
		m, ok := c.Columns[name]
		if !ok || m.Quantity != "interval_total" || m.Unit == "" {
			t.Errorf("column %s: %+v", name, m)
		}
		if m.Estimate != (m.CompletenessColumn != "") || m.Estimate != (m.Unit == "USD" || m.Unit == "percent") ||
			(m.CompletenessColumn != "" && c.Columns[m.CompletenessColumn].Unit != "count") {
			t.Errorf("column %s completeness %q", name, m.CompletenessColumn)
		}
	}
	if m := c.Columns["subscriptionKnownCostUSD"]; m.Channel != "subscription" || m.CompletenessColumn != "subscriptionUnpriced" || !m.Estimate {
		t.Errorf("%+v", m)
	}
	if m := c.Columns["billedCostUSD"]; m.Channel != "billed" || m.Unit != "USD" || m.CompletenessColumn != "billedUnpriced" || !m.Estimate {
		t.Errorf("%+v", m)
	}
	if m := c.Columns["knownCostUSD"]; m.Channel != "metered" || m.CompletenessColumn != "unpriced" {
		t.Errorf("%+v", m)
	}
	if m := c.Columns["subscriptionWeeklyPercent"]; m.Unit != "percent" || m.CompletenessColumn != "subscriptionWeeklyUnweighted" || !m.Estimate {
		t.Errorf("%+v", m)
	}
	if m := c.Columns["subscriptionPlanListUSD"]; m.Channel != "subscription" || m.Unit != "USD" || m.CompletenessColumn != "subscriptionPlanUnpriced" || !m.Estimate {
		t.Errorf("%+v", m)
	}
	if m := c.Columns["cacheWrite"]; m.Channel != "metered" || m.Unit != "tokens" || m.Estimate {
		t.Errorf("%+v", m)
	}
	// Keep clears exactly the columns not named.
	all.Keep([]string{"knownCostUSD", "subscriptionOutput", "subscriptionWeeklyPercent"})
	b, _ = json.Marshal(all)
	if string(b) != `{"knownCostUSD":["1"],"subscriptionOutput":[1],"subscriptionWeeklyPercent":[1]}` {
		t.Errorf("kept %s", b)
	}
}
