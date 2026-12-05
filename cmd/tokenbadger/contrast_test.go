package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestWebContrastAA is the WCAG 2.x AA contrast regression gate for the web
// dashboard. It parses the actual palette and text/background pairings from
// web/static/style.css (never a copied palette), computes relative-luminance
// ratios, and asserts >= 4.5:1 for normal text (>= 3:1 only for genuinely
// large text). See docs/qa/contrast-audit.md.
func TestWebContrastAA(t *testing.T) {
	path := filepath.Join("web", "static", "style.css")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("style.css not found at %s (test working directory %s): %v", path, mustGetwd(), err)
	}
	vars, rules := parseCSS(string(raw))
	if len(vars) == 0 || len(rules) == 0 {
		t.Fatalf("parsed no palette/rules from %s", path)
	}

	type pairing struct {
		name       string
		class      string // normal-text or large-text
		fgSelector string
		bgSelector string // empty means fgSelector carries the background
		underlying string // :root var composited under a translucent/own background
		threshold  float64
		exception  string // non-empty only for a named, justified exception
	}
	normal := 4.5
	pairings := []pairing{
		{name: "body text", class: "normal-text", fgSelector: "body", underlying: "--bg-primary", threshold: normal},
		{name: "muted text (.text-muted on card-active)", class: "normal-text", fgSelector: ".text-muted", underlying: "--bg-card-active", threshold: normal},
		{name: "footer muted text", class: "normal-text", fgSelector: ".app-footer", underlying: "--bg-secondary", threshold: normal},
		{name: "link", class: "normal-text", fgSelector: "a", underlying: "--bg-primary", threshold: normal},
		{name: "link visited", class: "normal-text", fgSelector: "a:visited", underlying: "--bg-primary", threshold: normal},
		{name: "link hover", class: "normal-text", fgSelector: "a:hover", underlying: "--bg-primary", threshold: normal},
		{name: "brand name", class: "normal-text", fgSelector: ".brand-name", underlying: "--bg-secondary", threshold: normal},
		{name: "header page title", class: "normal-text", fgSelector: ".header-page-title", underlying: "--bg-secondary", threshold: normal},
		{name: "snapshot label", class: "normal-text", fgSelector: ".snapshot-label", underlying: "--bg-secondary", threshold: normal},
		{name: "form placeholder", class: "normal-text", fgSelector: ".form-select::placeholder", bgSelector: ".form-input", underlying: "--bg-primary", threshold: normal},
		{name: "form input text", class: "normal-text", fgSelector: ".form-input", underlying: "--bg-primary", threshold: normal},
		{name: "ws status badge", class: "normal-text", fgSelector: ".ws-status-badge", underlying: "--bg-secondary", threshold: normal},
		{name: "ws status badge disconnected", class: "normal-text", fgSelector: ".ws-status-badge.disconnected", underlying: "--bg-secondary", threshold: normal},
		{name: "btn-secondary", class: "normal-text", fgSelector: ".btn-secondary", underlying: "--bg-primary", threshold: normal},
		{name: "btn-secondary hover", class: "normal-text", fgSelector: ".btn-secondary:hover", underlying: "--bg-primary", threshold: normal},
		{name: "btn-primary (dark on accent)", class: "normal-text", fgSelector: ".btn-primary", underlying: "--bg-primary", threshold: normal},
		{name: "nav tab", class: "normal-text", fgSelector: ".nav-tab", underlying: "--bg-secondary", threshold: normal},
		{name: "nav tab active", class: "normal-text", fgSelector: "a.nav-tab.active", underlying: "--bg-secondary", threshold: normal},
		{name: "nav group label", class: "normal-text", fgSelector: ".nav-group-label", underlying: "--bg-secondary", threshold: normal},
		{name: "nav tab badge", class: "normal-text", fgSelector: ".nav-tab .tab-badge", underlying: "--bg-secondary", threshold: normal},
		{name: "table header", class: "normal-text", fgSelector: ".data-table th", underlying: "--bg-card", threshold: normal},
		{name: "table header sortable hover", class: "normal-text", fgSelector: ".data-table th.sortable:hover", underlying: "--bg-card", threshold: normal},
		{name: "table cell", class: "normal-text", fgSelector: ".data-table td", underlying: "--bg-card", threshold: normal},
		{name: "badge-success", class: "normal-text", fgSelector: ".badge-success", underlying: "--bg-card", threshold: normal},
		{name: "badge-warning", class: "normal-text", fgSelector: ".badge-warning", underlying: "--bg-card", threshold: normal},
		{name: "badge-danger", class: "normal-text", fgSelector: ".badge-danger", underlying: "--bg-card", threshold: normal},
		{name: "badge-info", class: "normal-text", fgSelector: ".badge-info", underlying: "--bg-card", threshold: normal},
		{name: "badge-purple", class: "normal-text", fgSelector: ".badge-purple", underlying: "--bg-card", threshold: normal},
		{name: "badge-subtle", class: "normal-text", fgSelector: ".badge-subtle", underlying: "--bg-card", threshold: normal},
		{name: "badge-coordinator", class: "normal-text", fgSelector: ".badge-coordinator", underlying: "--bg-card", threshold: normal},
		{name: "badge-worker", class: "normal-text", fgSelector: ".badge-worker", underlying: "--bg-card", threshold: normal},
		{name: "chip", class: "normal-text", fgSelector: ".chip", underlying: "--bg-card", threshold: normal},
		{name: "ci-pill", class: "normal-text", fgSelector: ".ci-pill", underlying: "--bg-card", threshold: normal},
		{name: "ci-pill prior", class: "normal-text", fgSelector: ".ci-pill.prior", underlying: "--bg-card", threshold: normal},
		{name: "calibration provenance", class: "normal-text", fgSelector: ".calibration-provenance", underlying: "--bg-card", threshold: normal},
		{name: "calibration provenance prior", class: "normal-text", fgSelector: ".calibration-provenance.is-prior", underlying: "--bg-card", threshold: normal},
		{name: "calibration provenance measured", class: "normal-text", fgSelector: ".calibration-provenance.is-measured", underlying: "--bg-card", threshold: normal},
		{name: "source badge prior", class: "normal-text", fgSelector: ".source-prior", underlying: "--bg-card", threshold: normal},
		{name: "source badge measured", class: "normal-text", fgSelector: ".source-measured", underlying: "--bg-card", threshold: normal},
		{name: "source status active", class: "normal-text", fgSelector: ".source-status-active", underlying: "--bg-card", threshold: normal},
		{name: "source status past", class: "normal-text", fgSelector: ".source-status-past", underlying: "--bg-card", threshold: normal},
		{name: "alert-danger", class: "normal-text", fgSelector: ".alert-danger", underlying: "--bg-card", threshold: normal},
		{name: "alert-info", class: "normal-text", fgSelector: ".alert-info", underlying: "--bg-card", threshold: normal},
		{name: "highlight-red (worst solid surface)", class: "normal-text", fgSelector: ".highlight-red", underlying: "--bg-card-active", threshold: normal},
		{name: "highlight-green (worst solid surface)", class: "normal-text", fgSelector: ".highlight-green", underlying: "--bg-card-active", threshold: normal},
		{name: "highlight-amber (worst solid surface)", class: "normal-text", fgSelector: ".highlight-amber", underlying: "--bg-card-active", threshold: normal},
		{name: "highlight-purple (worst solid surface)", class: "normal-text", fgSelector: ".highlight-purple", underlying: "--bg-card-active", threshold: normal},
		{name: "chart legend item", class: "normal-text", fgSelector: ".legend-item", underlying: "--bg-primary", threshold: normal},
		{name: "chart provenance legend", class: "normal-text", fgSelector: ".edges-provenance-legend", underlying: "--bg-primary", threshold: normal},
		{name: "card tag (chart-adjacent label)", class: "normal-text", fgSelector: ".card-tag", underlying: "--bg-card", threshold: normal},
		{name: "xp kpi label", class: "normal-text", fgSelector: ".xp-kpi-label", bgSelector: ".xp-kpi", underlying: "--bg-primary", threshold: normal},
		{name: "xp kpi value (22px bold, large)", class: "large-text", fgSelector: ".xp-kpi-value", bgSelector: ".xp-kpi", underlying: "--bg-primary", threshold: 3.0},
		{name: "xp stat (26px bold, large)", class: "large-text", fgSelector: ".xp-stat", underlying: "--bg-primary", threshold: 3.0},
		{name: "xp status error", class: "normal-text", fgSelector: ".xp-status.xp-error", underlying: "--bg-primary", threshold: normal},
		{name: "xp ratio", class: "normal-text", fgSelector: ".xp-ratio", underlying: "--bg-card", threshold: normal},
		{name: "pf insufficient cell", class: "normal-text", fgSelector: "td.pf-insufficient", underlying: "--bg-primary", threshold: normal},
		{name: "pf plain text", class: "normal-text", fgSelector: ".pf-plain", underlying: "--bg-primary", threshold: normal},
		{name: "pf grain badge sdk", class: "normal-text", fgSelector: ".pf-grain-badge--sdk", bgSelector: ".pf-grain-badge", underlying: "--bg-primary", threshold: normal},
		{name: "pf grain badge core", class: "normal-text", fgSelector: ".pf-grain-badge--core", bgSelector: ".pf-grain-badge", underlying: "--bg-primary", threshold: normal},
		{name: "pf grain badge all", class: "normal-text", fgSelector: ".pf-grain-badge--all", bgSelector: ".pf-grain-badge", underlying: "--bg-primary", threshold: normal},
		{name: "pf grain option", class: "normal-text", fgSelector: ".pf-grain-option", underlying: "--bg-primary", threshold: normal},
		{name: "pf grain option name", class: "normal-text", fgSelector: ".pf-grain-option .pf-grain-name", bgSelector: ".pf-grain-option", underlying: "--bg-primary", threshold: normal},
		{name: "pf toc chip (link on card)", class: "normal-text", fgSelector: ".pf-toc-chip", underlying: "--bg-primary", threshold: normal},
	}
	// Explicit named exceptions: none. Any pairing below its threshold with
	// an empty exception string fails; a future exception must be added
	// here as a pairing with a non-empty justification, never silently skipped.
	if len(pairings) < 40 {
		t.Fatalf("contrast gate covers only %d pairings; expected at least 40", len(pairings))
	}
	t.Logf("pairing | fg | bg | ratio | threshold | class | verdict")
	failures := 0
	for _, p := range pairings {
		fgRule, ok := rules[p.fgSelector]
		if !ok {
			t.Errorf("%s: foreground selector %q not found in style.css (silent skip is a failure)", p.name, p.fgSelector)
			continue
		}
		fgRaw, ok := fgRule["color"]
		if !ok {
			t.Errorf("%s: selector %q has no color declaration", p.name, p.fgSelector)
			continue
		}
		bgSel := p.bgSelector
		if bgSel == "" {
			bgSel = p.fgSelector
		}
		bgRule, ok := rules[bgSel]
		if !ok {
			t.Errorf("%s: background selector %q not found in style.css", p.name, bgSel)
			continue
		}
		under, err := resolveVarColor(p.underlying, vars)
		if err != nil {
			t.Errorf("%s: underlying: %v", p.name, err)
			continue
		}
		bg, err := effectiveBackground(bgRule, vars, under)
		if err != nil {
			t.Errorf("%s: background: %v", p.name, err)
			continue
		}
		fg, err := parseColor(fgRaw, vars, bg)
		if err != nil {
			t.Errorf("%s: foreground %q: %v", p.name, fgRaw, err)
			continue
		}
		ratio := contrastRatio(fg, bg)
		verdict := "pass"
		if ratio < p.threshold {
			if p.exception != "" {
				verdict = "exception: " + p.exception
			} else {
				verdict = "FAIL"
				failures++
			}
		}
		t.Logf("%s | %s | %s | %.2f | %.1f | %s | %s", p.name, hexString(fg), hexString(bg), ratio, p.threshold, p.class, verdict)
	}
	if failures > 0 {
		t.Errorf("%d contrast pairing(s) below WCAG AA threshold with no named exception", failures)
	}
}

func mustGetwd() string {
	wd, _ := os.Getwd()
	return wd
}

var (
	cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssRuleRe    = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	cssVarRe     = regexp.MustCompile(`(--[\w-]+)\s*:\s*([^;]+);`)
)

func parseCSS(css string) (map[string]string, map[string]map[string]string) {
	css = cssCommentRe.ReplaceAllString(css, "")
	vars := map[string]string{}
	rules := map[string]map[string]string{}
	for _, m := range cssRuleRe.FindAllStringSubmatch(css, -1) {
		selectorText, body := strings.TrimSpace(m[1]), m[2]
		if selectorText == ":root" {
			for _, v := range cssVarRe.FindAllStringSubmatch(body, -1) {
				vars[v[1]] = strings.TrimSpace(v[2])
			}
		}
		decls := map[string]string{}
		for _, d := range strings.Split(body, ";") {
			k, v, ok := strings.Cut(d, ":")
			if ok {
				decls[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		for _, sel := range strings.Split(selectorText, ",") {
			sel = strings.Join(strings.Fields(sel), " ")
			if sel == "" || strings.HasPrefix(sel, "@") {
				continue
			}
			if rules[sel] == nil {
				rules[sel] = map[string]string{}
			}
			for k, v := range decls {
				rules[sel][k] = v
			}
		}
	}
	return vars, rules
}

type rgb struct{ r, g, b float64 }

func hexString(c rgb) string {
	return fmt.Sprintf("#%02x%02x%02x", int(math.Round(c.r)), int(math.Round(c.g)), int(math.Round(c.b)))
}

func resolveVarColor(name string, vars map[string]string) (rgb, error) {
	v, ok := vars[name]
	if !ok {
		return rgb{}, fmt.Errorf("custom property %s not defined in :root", name)
	}
	return parseColor(v, vars, rgb{})
}

func effectiveBackground(rule map[string]string, vars map[string]string, under rgb) (rgb, error) {
	raw := rule["background-color"]
	if raw == "" {
		raw = rule["background"]
	}
	if raw == "" {
		return under, nil
	}
	if strings.Contains(raw, "gradient") {
		return rgb{}, fmt.Errorf("gradient background %q is not a solid text surface; pair it with a solid underlying selector", raw)
	}
	return parseColor(raw, vars, under)
}

func parseColor(raw string, vars map[string]string, under rgb) (rgb, error) {
	v := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "!important"))
	if strings.HasPrefix(v, "var(") && strings.HasSuffix(v, ")") {
		inner := strings.TrimSuffix(strings.TrimPrefix(v, "var("), ")")
		name, fallback, _ := strings.Cut(inner, ",")
		name = strings.TrimSpace(name)
		if def, ok := vars[name]; ok {
			return parseColor(def, vars, under)
		}
		if strings.TrimSpace(fallback) != "" {
			return parseColor(strings.TrimSpace(fallback), vars, under)
		}
		return rgb{}, fmt.Errorf("unresolved var %s", name)
	}
	switch v {
	case "transparent", "none":
		return under, nil
	case "white", "#fff", "#ffffff":
		return rgb{255, 255, 255}, nil
	case "black", "#000", "#000000":
		return rgb{}, nil
	}
	if strings.HasPrefix(v, "#") {
		h := v[1:]
		if len(h) == 3 {
			h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
		}
		if len(h) != 6 {
			return rgb{}, fmt.Errorf("unsupported hex color %q", v)
		}
		n, err := strconv.ParseUint(h, 16, 32)
		if err != nil {
			return rgb{}, err
		}
		return rgb{float64(n >> 16 & 0xff), float64(n >> 8 & 0xff), float64(n & 0xff)}, nil
	}
	if strings.HasPrefix(v, "rgb") {
		open, closeIdx := strings.Index(v, "("), strings.LastIndex(v, ")")
		if open < 0 || closeIdx < 0 {
			return rgb{}, fmt.Errorf("bad rgb color %q", v)
		}
		parts := strings.Split(v[open+1:closeIdx], ",")
		if len(parts) < 3 {
			return rgb{}, fmt.Errorf("bad rgb color %q", v)
		}
		nums := make([]float64, len(parts))
		for i, p := range parts {
			f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
			if err != nil {
				return rgb{}, err
			}
			nums[i] = f
		}
		if len(nums) == 4 {
			a := nums[3]
			return rgb{nums[0]*a + under.r*(1-a), nums[1]*a + under.g*(1-a), nums[2]*a + under.b*(1-a)}, nil
		}
		return rgb{nums[0], nums[1], nums[2]}, nil
	}
	// A shorthand like "var(--bg-card) ..." or a solid colour followed by
	// other background tokens: try the first token.
	if fields := strings.Fields(v); len(fields) > 1 {
		return parseColor(fields[0], vars, under)
	}
	return rgb{}, fmt.Errorf("unsupported color %q", v)
}

func relativeLuminance(c rgb) float64 {
	lin := func(x float64) float64 {
		x /= 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.r) + 0.7152*lin(c.g) + 0.0722*lin(c.b)
}

func contrastRatio(a, b rgb) float64 {
	x, y := relativeLuminance(a), relativeLuminance(b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}
