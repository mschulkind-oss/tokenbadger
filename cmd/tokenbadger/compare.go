package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"io"
	"os"
)

func runCompare(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	input := fs.String("input", "", "complete private schema-3 collect JSON")
	left := fs.String("left-provider", "deepseek", "requested route label")
	right := fs.String("right-provider", "openrouter", "requested route label")
	model := fs.String("model-family", "deepseek-v4.1-flash", "exact supported model family")
	grain := fs.String("grain", "sdk_stream_invocation", "sdk_stream_invocation, sdk_assistant_message, legacy_tokrate, transport_generation_attempt, all")
	since := fs.String("since", "", "inclusive invocation UTC lower bound")
	asof := fs.String("as-of", "", "inclusive invocation UTC upper bound")
	prompt := fs.Int64("prompt-bin", 100000, "prompt bin width in tokens")
	output := fs.Int64("output-bin", 1000, "output bin width in tokens")
	cache := fs.Float64("cache-bin", .1, "cache share bin width")
	min := fs.Int("min-count", 5, "minimum eligible calls per route in matched cohort")
	partial := fs.Bool("allow-partial", false, "accept capped populations, always marked partial")
	cardVersion := fs.String("card-version", "", "baseline rate card version for counterfactual reprice")
	parityCacheHit := fs.Float64("parity-cache-hit", -1, "settled parity cache hit rate in [0,1] (negative uses observed rate)")
	format := fs.String("format", "json", "json or text")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *input == "" || (*format != "json" && *format != "text") || (*parityCacheHit != -1 && (*parityCacheHit < 0 || *parityCacheHit > 1)) {
		fmt.Fprintln(diag, "invalid flags")
		return 1
	}
	start, end, err := parseWindow(*since, *asof)
	if err != nil {
		fmt.Fprintln(diag, "invalid window")
		return 1
	}
	st, err := os.Lstat(*input)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 512<<20 {
		fmt.Fprintln(diag, "invalid or oversized input")
		return 1
	}
	f, err := os.Open(*input)
	if err != nil {
		return 1
	}
	defer f.Close()
	var in local.ComparisonInput
	d := json.NewDecoder(io.LimitReader(f, 512<<20))
	if d.Decode(&in) != nil {
		fmt.Fprintln(diag, "invalid collect JSON")
		return 1
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		fmt.Fprintln(diag, "trailing input")
		return 1
	}
	var parityPtr *float64
	if *parityCacheHit >= 0 {
		v := *parityCacheHit
		parityPtr = &v
	}
	r, code, err := derive.Compare(in, derive.CompareOptions{Left: *left, Right: *right, Model: *model, Grain: *grain, Since: start, AsOf: end, PromptBin: *prompt, OutputBin: *output, CacheBin: *cache, Min: *min, AllowPartial: *partial, CardVersion: *cardVersion, ParityCacheHitRate: parityPtr})
	if err != nil {
		fmt.Fprintln(diag, err)
		return 1
	}
	if *format == "text" {
		_, err = io.WriteString(out, derive.RenderComparisonText(r))
	} else {
		err = json.NewEncoder(out).Encode(r)
	}
	if err != nil {
		return 1
	}
	return code
}
