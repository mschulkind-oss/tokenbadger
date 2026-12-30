package backtest

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
)

func timeParse(s string) (time.Time, error) {
	t, e := time.Parse(time.RFC3339Nano, s)
	if e != nil {
		return t, fail("invalid-schema")
	}
	return t.UTC(), nil
}
func pointer(value any, path string) (any, error) {
	if path == "" {
		return value, nil
	}
	if !strings.HasPrefix(path, "/") {
		return nil, fail("invalid-schema")
	}
	for _, part := range strings.Split(path[1:], "/") {
		for i := 0; i < len(part); i++ {
			if part[i] == '~' && (i+1 == len(part) || part[i+1] != '0' && part[i+1] != '1') {
				return nil, fail("invalid-schema")
			}
			if part[i] == '~' {
				i++
			}
		}
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		switch v := value.(type) {
		case map[string]any:
			var ok bool
			value, ok = v[part]
			if !ok {
				return nil, fail("invalid-schema")
			}
		case []any:
			n, e := strconv.Atoi(part)
			if e != nil || n < 0 || n >= len(v) || strconv.Itoa(n) != part {
				return nil, fail("invalid-schema")
			}
			value = v[n]
		default:
			return nil, fail("invalid-schema")
		}
	}
	return value, nil
}
func stringList(v any) ([]string, error) {
	a, ok := v.([]any)
	if !ok {
		return nil, fail("invalid-schema")
	}
	s := []string{}
	seen := map[string]bool{}
	for _, v := range a {
		x, ok := v.(string)
		if !ok || x == "" || seen[x] {
			return nil, fail("invalid-schema")
		}
		seen[x] = true
		s = append(s, x)
	}
	return s, nil
}

var requiredColumns = []string{"bill_billing_period_start_date", "bill_billing_period_end_date", "line_item_usage_start_date", "line_item_usage_end_date", "line_item_usage_account_id", "line_item_product_code", "line_item_usage_type", "line_item_operation", "line_item_usage_amount", "line_item_currency_code", "line_item_line_item_type", "line_item_unblended_cost", "pricing_unit"}
var optionalColumns = []string{"product_sku", "product", "bill_payer_account_id", "bill_invoice_id", "line_item_net_unblended_cost", "pricing_public_on_demand_cost", "pricing_public_on_demand_rate"}

type admittedDelivery struct {
	delivery
	headers    []string
	start, end time.Time
	revision   string
}

func admit(r *inputs, name string, s scope) (admittedDelivery, error) {
	var a admittedDelivery
	_, e := r.json(name, maxRecord, &a.delivery)
	if e != nil {
		return a, e
	}
	d := a.delivery
	if d.Version != 1 || d.Kind != "offline-billing-delivery" || !validProvenance(d.Provenance) || d.Configuration.Table != "COST_AND_USAGE_REPORT" || (d.Configuration.Granularity != "DAILY" && d.Configuration.Granularity != "HOURLY") || (d.Maturity != "provisional" && d.Maturity != "unspecified") || len(d.Files) > maxKeys {
		return a, fail("invalid-schema")
	}
	if _, e = timeParse(d.AcquiredAt); e != nil {
		return a, e
	}
	var original any
	h, e := r.json(d.Manifest.Path, maxRecord, &original)
	if e != nil {
		return a, e
	}
	if !hashPattern.MatchString(d.Manifest.SHA256) || h != d.Manifest.SHA256 {
		return a, fail("incomplete-delivery")
	}
	v, e := pointer(original, d.Manifest.ColumnsPointer)
	if e != nil {
		return a, e
	}
	a.headers, e = stringList(v)
	if e != nil {
		return a, e
	}
	v, e = pointer(original, d.Manifest.FilesPointer)
	if e != nil {
		return a, e
	}
	objects, e := stringList(v)
	if e != nil {
		return a, e
	}
	v, e = pointer(original, d.Manifest.PeriodStartPointer)
	if e != nil {
		return a, e
	}
	start, ok := v.(string)
	if !ok {
		return a, fail("invalid-schema")
	}
	v, e = pointer(original, d.Manifest.PeriodEndPointer)
	if e != nil {
		return a, e
	}
	end, ok := v.(string)
	if !ok {
		return a, fail("invalid-schema")
	}
	a.start, e = timeParse(start)
	if e != nil {
		return a, e
	}
	a.end, e = timeParse(end)
	if e != nil {
		return a, e
	}
	month := time.Date(a.start.Year(), a.start.Month(), 1, 0, 0, 0, 0, time.UTC)
	lo, hi, _ := s.Interval.times()
	if a.start != month || a.end != month.AddDate(0, 1, 0) || d.Partition != month.Format("2006-01") || lo.Before(a.start) || hi.After(a.end) {
		return a, fail("invalid-schema")
	}
	headerSet := map[string]bool{}
	for _, x := range a.headers {
		headerSet[x] = true
	}
	mapped := map[string]bool{}
	allowed := map[string]bool{}
	for _, x := range append(append([]string{}, requiredColumns...), optionalColumns...) {
		allowed[x] = true
	}
	for logical, header := range d.Columns {
		if !allowed[logical] || !headerSet[header] || mapped[header] {
			return a, fail("invalid-schema")
		}
		mapped[header] = true
	}
	for _, x := range requiredColumns {
		if d.Columns[x] == "" {
			return a, fail("invalid-schema")
		}
	}
	if len(objects) != len(d.Files) {
		return a, fail("incomplete-delivery")
	}
	set := map[string]bool{}
	for _, x := range objects {
		set[x] = true
	}
	paths := map[string]bool{}
	for _, f := range d.Files {
		if !set[f.ObjectKey] || paths[f.Path] || !hashPattern.MatchString(f.SHA256) || f.Bytes < 0 {
			return a, fail("incomplete-delivery")
		}
		delete(set, f.ObjectKey)
		paths[f.Path] = true
		file, e := r.open(f.Path)
		if e != nil {
			return a, e
		}
		info, e := file.Stat()
		file.Close()
		if e != nil {
			return a, fail("input-unavailable")
		}
		if info.Size() != f.Bytes {
			return a, fail("incomplete-delivery")
		}
	}
	// Paths and acquisition times deliberately do not affect revision identity.
	sorted := append([]deliveryFile(nil), d.Files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ObjectKey < sorted[j].ObjectKey })
	hash := sha256.New()
	fmt.Fprintf(hash, "%d:%s", len(h), h)
	for _, f := range sorted {
		fmt.Fprintf(hash, "%d:%s%d:%s%d;", len(f.ObjectKey), f.ObjectKey, len(f.SHA256), f.SHA256, f.Bytes)
	}
	a.revision = fmt.Sprintf("%x", hash.Sum(nil))
	return a, nil
}

type csvLimitReader struct {
	r      io.Reader
	inputs *inputs
	record int
	quoted bool
}

func (r *csvLimitReader) Read(b []byte) (int, error) {
	n, e := r.r.Read(b)
	r.inputs.decoded += int64(n)
	if r.inputs.decoded > maxBytes {
		return 0, fail("bound-exceeded")
	}
	for _, c := range b[:n] {
		r.record++
		if r.record > maxRecord {
			return 0, fail("bound-exceeded")
		}
		if c == '"' {
			r.quoted = !r.quoted
		}
		if c == '\n' && !r.quoted {
			r.record = 0
		}
	}
	return n, e
}

type billingRow struct {
	source                                                        sourceSelector
	account, currency, lineType, quantity, unblended, public, net string
	start, end                                                    time.Time
	dated                                                         bool
	periodStart, periodEnd                                        time.Time
}

func parseBilling(row []string, index map[string]int) (billingRow, error) {
	get := func(k string) string {
		if i, ok := index[k]; ok {
			return row[i]
		}
		return ""
	}
	b := billingRow{source: sourceSelector{ProductCode: get("line_item_product_code"), UsageType: get("line_item_usage_type"), Operation: get("line_item_operation"), SKU: get("product_sku"), Unit: get("pricing_unit")}, account: get("line_item_usage_account_id"), currency: get("line_item_currency_code"), lineType: get("line_item_line_item_type"), quantity: get("line_item_usage_amount"), unblended: get("line_item_unblended_cost"), public: get("pricing_public_on_demand_cost"), net: get("line_item_net_unblended_cost")}
	if b.currency == "" || !label(b.currency) || b.lineType == "" || len(b.lineType) > 128 {
		return b, fail("invalid-schema")
	}
	for _, x := range []string{b.quantity, b.unblended, b.public, b.net, get("pricing_public_on_demand_rate")} {
		if x != "" {
			if _, e := decimal(x); e != nil {
				return b, e
			}
		}
	}
	if b.quantity != "" {
		v, _ := decimal(b.quantity)
		if v.Sign() < 0 {
			return b, fail("invalid-schema")
		}
	}
	var e error
	b.periodStart, e = timeParse(get("bill_billing_period_start_date"))
	if e != nil {
		return b, e
	}
	b.periodEnd, e = timeParse(get("bill_billing_period_end_date"))
	if e != nil {
		return b, e
	}
	start, end := get("line_item_usage_start_date"), get("line_item_usage_end_date")
	if start != "" {
		b.start, e = timeParse(start)
		if e != nil {
			return b, e
		}
	}
	if end != "" {
		b.end, e = timeParse(end)
		if e != nil {
			return b, e
		}
	}
	b.dated = start != "" && end != ""
	if b.dated && !b.start.Before(b.end) {
		return b, fail("invalid-schema")
	}
	if product := get("product"); product != "" {
		if e = uniqueJSON([]byte(product)); e != nil {
			return b, e
		}
		var m map[string]any
		if json.Unmarshal([]byte(product), &m) != nil || m == nil {
			return b, fail("invalid-schema")
		}
	}
	return b, nil
}
func streamDelivery(r *inputs, a admittedDelivery, visit func(billingRow) error) error {
	for _, entry := range a.Files {
		e := func() error {
			file, e := r.open(entry.Path)
			if e != nil {
				return e
			}
			defer file.Close()
			h := sha256.New()
			raw := io.TeeReader(&contextReader{ctx: r.ctx, r: file}, h)
			var reader io.Reader = raw
			if strings.HasSuffix(entry.Path, ".gz") {
				z, e := gzip.NewReader(raw)
				if e != nil {
					return fail("invalid-schema")
				}
				defer z.Close()
				reader = z
			}
			csvReader := csv.NewReader(&csvLimitReader{r: reader, inputs: r})
			header, e := csvReader.Read()
			if e == io.EOF {
				if len(a.headers) != 0 {
					return fail("invalid-schema")
				}
			} else if e != nil {
				return classifyCSV(e)
			}
			if len(header) != len(a.headers) {
				return fail("invalid-schema")
			}
			seen := map[string]bool{}
			index := map[string]int{}
			expected := map[string]bool{}
			for _, x := range a.headers {
				expected[x] = true
			}
			for i, x := range header {
				if !expected[x] || seen[x] {
					return fail("invalid-schema")
				}
				seen[x] = true
				for logical, physical := range a.Columns {
					if physical == x {
						index[logical] = i
					}
				}
			}
			for {
				row, e := csvReader.Read()
				if e == io.EOF {
					break
				}
				if e != nil {
					return classifyCSV(e)
				}
				if e = r.row(); e != nil {
					return e
				}
				b, e := parseBilling(row, index)
				if e != nil {
					return e
				}
				if b.periodStart != a.start || b.periodEnd != a.end {
					return fail("invalid-schema")
				}
				if e = visit(b); e != nil {
					return e
				}
			}
			sum := fmt.Sprintf("%x", h.Sum(nil))
			if sum != entry.SHA256 {
				return fail("incomplete-delivery")
			}
			id := r.identities[entry.Path]
			id.hash = sum
			r.identities[entry.Path] = id
			return nil
		}()
		if e != nil {
			return e
		}
	}
	return nil
}
func classifyCSV(e error) error {
	if s, ok := e.(safeError); ok {
		return s
	}
	return fail("invalid-schema")
}
func normalizedTokens(q, m string) (string, error) {
	a, e := decimal(q)
	if e != nil {
		return "", e
	}
	b, e := decimal(m)
	if e != nil {
		return "", e
	}
	a.Mul(a, b)
	if !a.IsInt() || a.Sign() < 0 {
		return "", fail("invalid-schema")
	}
	if !a.Num().IsInt64() {
		return "", fail("bound-exceeded")
	}
	return a.Num().String(), nil
}
func boundedTokenSum(a, b string) (string, error) {
	x, _ := new(big.Int).SetString(a, 10)
	y, _ := new(big.Int).SetString(b, 10)
	if x == nil || y == nil {
		return "", fail("invalid-schema")
	}
	x.Add(x, y)
	if !x.IsInt64() {
		return "", fail("bound-exceeded")
	}
	return x.String(), nil
}
