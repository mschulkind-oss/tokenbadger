package quota

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

const (
	agyLoadCodeAssistDaily = "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist"
	agyLoadCodeAssistProd  = "https://cloudcode-pa.googleapis.com/v1internal:loadCodeAssist"
	agyLoadCodeAssistUA    = "antigravity"
	agyPlanCacheTTL        = 15 * time.Minute
	agyKeyringPrefix       = "go-keyring-base64:"
	agyMaxPlanChars        = 32
)

type loadCodeAssistTier struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type loadCodeAssistBody struct {
	CurrentTier *loadCodeAssistTier `json:"currentTier"`
	PaidTier    *loadCodeAssistTier `json:"paidTier"`
	Response    *struct {
		CurrentTier *loadCodeAssistTier `json:"currentTier"`
		PaidTier    *loadCodeAssistTier `json:"paidTier"`
	} `json:"response"`
}

func parseLoadCodeAssistPlan(body []byte) string {
	var parsed loadCodeAssistBody
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ""
	}
	tiers := []*loadCodeAssistTier{parsed.PaidTier, parsed.CurrentTier}
	if parsed.Response != nil {
		tiers = append(tiers, parsed.Response.PaidTier, parsed.Response.CurrentTier)
	}
	for _, t := range tiers {
		if t == nil {
			continue
		}
		switch strings.TrimSpace(t.ID) {
		case "g1-ultra-lite-tier":
			return "Ultra 5x"
		case "g1-ultra-tier":
			return "Ultra 20x"
		case "g1-pro-tier", "google_ai_pro":
			return "Pro"
		case "free-tier":
			return "Free"
		}
		if formatted := formatAntigravityPlanName(t.Name); formatted != "" {
			return formatted
		}
	}
	return ""
}

func formatAntigravityPlanName(raw string) string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '_' || r == '-'
	})
	if len(fields) == 0 {
		return ""
	}
	lower := make([]string, len(fields))
	for i, w := range fields {
		lower[i] = strings.ToLower(w)
	}
	for _, pair := range [][2]string{{"ultra", "Ultra"}, {"pro", "Pro"}, {"free", "Free"}} {
		for _, w := range lower {
			if w == pair[0] {
				return pair[1]
			}
		}
	}
	for i, w := range lower {
		if len(w) > 0 {
			lower[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	out := strings.Join(lower, " ")
	if len(out) > agyMaxPlanChars {
		out = strings.TrimRight(out[:agyMaxPlanChars], " ")
	}
	return out
}

func parseAntigravityKeyringToken(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if encoded, ok := strings.CutPrefix(raw, agyKeyringPrefix); ok {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if err != nil {
			return ""
		}
		raw = string(decoded)
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		return ""
	}
	if nested, ok := root["token"].(map[string]any); ok {
		for _, key := range []string{"access_token", "accessToken", "token"} {
			if s, ok := nested[key].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	for _, key := range []string{"access_token", "accessToken", "token"} {
		if s, ok := root[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func lookupAntigravityKeyringToken(ctx context.Context) string {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "secret-tool", "lookup", "service", "gemini", "username", "antigravity").Output()
	if err != nil {
		return ""
	}
	return parseAntigravityKeyringToken(string(out))
}

func (n *NativeProber) resolveAntigravityPlan(ctx context.Context, now time.Time) string {
	n.mu.Lock()
	if n.agyPlan != "" && !n.agyPlanAt.IsZero() && now.Sub(n.agyPlanAt) < agyPlanCacheTTL {
		cached := n.agyPlan
		n.mu.Unlock()
		return cached
	}
	n.mu.Unlock()

	lookup := n.agyTokenLookup
	if lookup == nil {
		lookup = lookupAntigravityKeyringToken
	}
	accessToken := lookup(ctx)
	if accessToken == "" {
		return ""
	}

	urls := []string{agyLoadCodeAssistDaily, agyLoadCodeAssistProd}
	if n.AgyLoadCodeAssistURL != "" {
		urls = []string{n.AgyLoadCodeAssistURL}
	}

	for _, u := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader([]byte("{}")))
		if err != nil {
			continue
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", agyLoadCodeAssistUA)

		resp, err := n.httpClient().Do(req)
		if err != nil {
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, nativeMaxBodyBytes))
		_ = resp.Body.Close()
		if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return ""
			}
			continue
		}
		if plan := parseLoadCodeAssistPlan(body); plan != "" {
			n.mu.Lock()
			n.agyPlan = plan
			n.agyPlanAt = now
			n.mu.Unlock()
			return plan
		}
	}
	return ""
}
