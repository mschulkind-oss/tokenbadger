package wire

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // zone names must resolve on hosts without a zoneinfo directory

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

// MaxBuckets is design §6.5's limit.
const MaxBuckets = 400

const (
	defaultWindow = 24 * time.Hour
	defaultZone   = "America/New_York"
)

var sessionID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

func refuse(code string) error { return &Error{Status: 400, Code: code} }

// check refuses parameters outside allowed, then any given more than once.
func check(v url.Values, allowed ...string) error {
	ok := map[string]bool{}
	for _, a := range allowed {
		ok[a] = true
	}
	for k := range v {
		if !ok[k] {
			return refuse("unknown-parameter")
		}
	}
	for _, vals := range v {
		if len(vals) > 1 {
			return refuse("repeated-parameter")
		}
	}
	return nil
}

// instant reads an optional RFC 3339 parameter.
func instant(v url.Values, key string) (*time.Time, error) {
	vals, ok := v[key]
	if !ok {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, vals[0])
	if err != nil {
		return nil, refuse("invalid-time")
	}
	t = t.UTC()
	return &t, nil
}

// span reads from and to, refusing a from that is not before to.
func span(v url.Values) (from, to *time.Time, err error) {
	if from, err = instant(v, "from"); err != nil {
		return nil, nil, err
	}
	if to, err = instant(v, "to"); err != nil {
		return nil, nil, err
	}
	if from != nil && to != nil && !from.Before(*to) {
		return nil, nil, refuse("invalid-range")
	}
	return from, to, nil
}

// window fills the 24 hours ending now around whichever end is missing.
func window(from, to *time.Time, now time.Time) (time.Time, time.Time, error) {
	switch {
	case from != nil && to != nil:
		return *from, *to, nil
	case from != nil:
		if !from.Before(now) {
			return time.Time{}, time.Time{}, refuse("invalid-range")
		}
		return *from, now, nil
	case to != nil:
		return to.Add(-defaultWindow), *to, nil
	}
	return now.Add(-defaultWindow), now, nil
}

// ParseStatus refuses any query parameter.
func ParseStatus(v url.Values) error { return check(v) }

// ParseCoordinators reads from, to, workspace; default range is the 24 hours ending now.
func ParseCoordinators(v url.Values, now time.Time) (CoordinatorsQuery, error) {
	if err := check(v, "from", "to", "workspace"); err != nil {
		return CoordinatorsQuery{}, err
	}
	from, to, err := span(v)
	if err != nil {
		return CoordinatorsQuery{}, err
	}
	q := CoordinatorsQuery{Source: "explicit", Workspace: v.Get("workspace")}
	if from == nil && to == nil {
		q.Source = "default"
	}
	if q.From, q.To, err = window(from, to, now.UTC()); err != nil {
		return CoordinatorsQuery{}, err
	}
	return q, nil
}

// ParseSession reads harness, from, to, sinceModel, repriceAs for a session id.
func ParseSession(id string, v url.Values) (SessionQuery, error) {
	if !sessionID.MatchString(id) {
		return SessionQuery{}, refuse("invalid-session-id")
	}
	if err := check(v, "harness", "from", "to", "sinceModel", "repriceAs"); err != nil {
		return SessionQuery{}, err
	}
	q := SessionQuery{Session: id, SinceModel: v.Get("sinceModel"), RepriceAs: v.Get("repriceAs")}
	if _, ok := v["harness"]; ok {
		switch h := event.Harness(v.Get("harness")); h {
		case event.Claude, event.Pi, event.Antigravity:
			q.Harness = h
		default:
			return SessionQuery{}, refuse("invalid-harness")
		}
	}
	var err error
	if q.From, q.To, err = span(v); err != nil {
		return SessionQuery{}, err
	}
	return q, nil
}

// Buckets are the series bucket sizes, smallest first.
var Buckets = []string{"minute", "5min", "15min", "hour", "day"}

// GroupDims are the dimensions a series can group by.
var GroupDims = []string{"model", "workspace", "role", "harness", "channel"}

// MaxGroupDims is how many dimensions one series may combine.
const MaxGroupDims = 3

// MaxCells limits a series answer to this many values (groups times buckets).
const MaxCells = 60000

// Layouts are the series value layouts: a usage object per bucket, or one array per counter.
var Layouts = []string{"objects", "columns"}

// BucketStep is the fixed length of a bucket shorter than an hour, else 0.
func BucketStep(bucket string) time.Duration {
	switch bucket {
	case "minute":
		return time.Minute
	case "5min":
		return 5 * time.Minute
	case "15min":
		return 15 * time.Minute
	}
	return 0
}

// GroupNone is the groupBy value for one total with no grouping.
const GroupNone = "none"

// SplitGroupBy returns groupBy's dimensions (none for GroupNone), or false when one is unknown, repeated or
// beyond MaxGroupDims.
func SplitGroupBy(groupBy string) ([]string, bool) {
	if groupBy == GroupNone {
		return []string{}, true
	}
	dims := strings.Split(groupBy, ",")
	if len(dims) > MaxGroupDims {
		return nil, false
	}
	for i, d := range dims {
		if !slices.Contains(GroupDims, d) || slices.Contains(dims[:i], d) {
			return nil, false
		}
	}
	return dims, true
}

// floor returns the start of t's bucket in zone.
func floor(t time.Time, bucket string, zone *time.Location) time.Time {
	t = t.In(zone)
	if step := BucketStep(bucket); step > 0 {
		// Truncate aligns to UTC; every zone in use today is offset by a multiple of 15 minutes, so the
		// bucket also starts on a quarter hour of the zone's clock.
		return t.Truncate(step)
	}
	if bucket == "day" {
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, zone)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, zone)
}

// NextBucket returns the start of the bucket after the one starting at t.
func NextBucket(t time.Time, bucket string) time.Time {
	if step := BucketStep(bucket); step > 0 {
		return t.Add(step)
	}
	if bucket == "day" {
		return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
	}
	return t.Add(time.Hour)
}

// ParseSeries reads from, to, bucket, timezone, groupBy, layout and the workspace, model, harness, role and
// channel filters, and enforces 400 buckets. An empty filter is no filter.
func ParseSeries(v url.Values, now time.Time) (SeriesQuery, error) {
	if err := check(v, "from", "to", "bucket", "timezone", "groupBy", "workspace", "layout", "model", "harness", "role", "channel", "columns"); err != nil {
		return SeriesQuery{}, err
	}
	q := SeriesQuery{Bucket: "hour", ZoneName: defaultZone, GroupBy: "model", Workspace: v.Get("workspace"), Layout: "objects",
		Model: v.Get("model"), Harness: v.Get("harness"), Role: v.Get("role"), Channel: v.Get("channel")}
	if _, ok := v["bucket"]; ok {
		q.Bucket = v.Get("bucket")
		if !slices.Contains(Buckets, q.Bucket) {
			return SeriesQuery{}, refuse("invalid-bucket")
		}
	}
	if _, ok := v["groupBy"]; ok {
		q.GroupBy = v.Get("groupBy")
		if _, ok := SplitGroupBy(q.GroupBy); !ok {
			return SeriesQuery{}, refuse("invalid-group")
		}
	}
	if _, ok := v["layout"]; ok {
		q.Layout = v.Get("layout")
		if !slices.Contains(Layouts, q.Layout) {
			return SeriesQuery{}, refuse("invalid-layout")
		}
	}
	if _, ok := v["columns"]; ok {
		q.Columns = strings.Split(v.Get("columns"), ",")
		for i, c := range q.Columns {
			if q.Layout != "columns" || !slices.Contains(ColumnNames, c) || slices.Contains(q.Columns[:i], c) {
				return SeriesQuery{}, refuse("invalid-columns")
			}
		}
	}
	if _, ok := v["timezone"]; ok {
		q.ZoneName = v.Get("timezone")
	}
	if q.ZoneName == "" || q.ZoneName == "Local" {
		return SeriesQuery{}, refuse("invalid-timezone")
	}
	zone, err := time.LoadLocation(q.ZoneName)
	if err != nil {
		return SeriesQuery{}, refuse("invalid-timezone")
	}
	q.Zone = zone
	from, to, err := span(v)
	if err != nil {
		return SeriesQuery{}, err
	}
	q.RequestedFrom, q.RequestedTo, q.Asked = from, to, true
	start, end, err := window(from, to, now.UTC())
	if err != nil {
		return SeriesQuery{}, err
	}
	q.From = floor(start, q.Bucket, zone)
	q.To = floor(end, q.Bucket, zone)
	if q.To.Before(end) {
		q.To = NextBucket(q.To, q.Bucket)
	}
	n := 0
	for t := q.From; t.Before(q.To); t = NextBucket(t, q.Bucket) {
		if n++; n > MaxBuckets {
			return SeriesQuery{}, refuse("too-many-buckets")
		}
	}
	return q, nil
}

// ParseCoverage reads from, to, workspace.
func ParseCoverage(v url.Values) (CoverageQuery, error) {
	if err := check(v, "from", "to", "workspace"); err != nil {
		return CoverageQuery{}, err
	}
	from, to, err := span(v)
	if err != nil {
		return CoverageQuery{}, err
	}
	return CoverageQuery{From: from, To: to, Workspace: v.Get("workspace")}, nil
}
