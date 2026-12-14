package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/agy"
)

// agyUsageTimeout bounds one `agy usage --json` run. A cold start of the agy
// CLI takes several seconds.
const agyUsageTimeout = 30 * time.Second

// agyUsageReport is the subset of `agy usage --json` this probe reads: the
// account-wide quota groups under command.data.groups[].buckets[].
type agyUsageReport struct {
	Status  string `json:"status"`
	Command struct {
		Data struct {
			Groups []struct {
				Name    string `json:"name"`
				Buckets []struct {
					ID                string   `json:"id"`
					Window            string   `json:"window"`
					Disabled          bool     `json:"disabled"`
					RemainingFraction *float64 `json:"remaining_fraction"`
					ResetTime         string   `json:"reset_time"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

func (n *NativeProber) lookAgy() (string, error) {
	if n.agyLookPath != nil {
		return n.agyLookPath("agy")
	}
	return exec.LookPath("agy")
}

func (n *NativeProber) runAgyUsage(ctx context.Context) ([]byte, error) {
	if n.agyUsage != nil {
		return n.agyUsage(ctx)
	}
	path, err := n.lookAgy()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, agyUsageTimeout)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, path, "usage", "--json")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("agy usage --json: %w: %s", err, msg)
	}
	return out, nil
}

// parseAgyUsageJSON turns `agy usage --json` output into a snapshot observed
// at now. A disabled bucket (a 5-hour limit that does not currently apply) is
// kept as a Disabled window with no percent, so the bar set never shifts.
func parseAgyUsageJSON(planID string, now time.Time, body []byte) (*QuotaSnapshot, error) {
	var rep agyUsageReport
	if err := json.Unmarshal(body, &rep); err != nil {
		return nil, fmt.Errorf("parse agy usage output: %w", err)
	}
	if rep.Status != "" && !strings.EqualFold(rep.Status, "SUCCESS") {
		return nil, fmt.Errorf("agy usage reported status %q", rep.Status)
	}
	var res agy.Result
	active := 0
	for _, g := range rep.Command.Data.Groups {
		for _, b := range g.Buckets {
			if b.RemainingFraction == nil && !b.Disabled {
				continue
			}
			e := agy.QuotaEdge{
				Bucket:            b.ID,
				Window:            b.Window,
				RemainingFraction: b.RemainingFraction,
				ObservedAt:        &now,
				Disabled:          b.Disabled,
			}
			if e.RemainingFraction == nil {
				one := 1.0
				e.RemainingFraction = &one
			}
			if b.ResetTime != "" {
				t, err := time.Parse(time.RFC3339, b.ResetTime)
				if err != nil {
					return nil, fmt.Errorf("agy usage bucket %q: bad reset_time %q", b.ID, b.ResetTime)
				}
				t = t.UTC()
				e.ResetTime = &t
			}
			res.QuotaEdges = append(res.QuotaEdges, e)
			if !b.Disabled {
				active++
			}
		}
	}
	if active == 0 {
		return nil, errors.New("agy usage output contained no active quota buckets")
	}
	return parseAntigravityResult(planID, now, res)
}

// probeAntigravity reads live account quota from `agy usage --json`. There is
// no fallback source: when agy cannot answer, the probe fails visibly.
func (n *NativeProber) probeAntigravity(ctx context.Context, planID string, now time.Time) (*QuotaSnapshot, error) {
	body, err := n.runAgyUsage(ctx)
	if err != nil {
		reason := fmt.Sprintf("agy usage unavailable: %v", err)
		var ee *exec.Error
		if errors.As(err, &ee) {
			n.recordMissingCredentials("antigravity", now, reason)
			return nil, &UnavailableError{PlanID: planID, Vendor: "antigravity", Reason: reason}
		}
		n.recordFailure("antigravity", now, 0, nil, reason)
		return nil, errors.New(reason)
	}
	snap, err := parseAgyUsageJSON(planID, now, body)
	if err != nil {
		n.recordFailure("antigravity", now, 0, nil, err.Error())
		return nil, err
	}
	if tier := n.resolveAntigravityPlan(ctx, now); tier != "" {
		snap.PlanType = tier
	}
	n.recordSuccess("antigravity")
	return snap, nil
}
