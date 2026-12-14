package quota

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	codexBrokerSocket = "YOLO_OPENAI_ACCESS_SOCKET"
	// codexUsageURL is the fixed subscription usage endpoint. A broker grant is
	// only ever sent here, never to an overridden URL.
	codexUsageURL = "https://chatgpt.com/backend-api/wham/usage"
)

// Ask on every quota tick. Yolo reuses a fresh grant and serializes renewals
// with Pi. Never include the helper's output in errors or quota telemetry.
func (n *NativeProber) brokerCodexAccess(ctx context.Context) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, nativePerVendorTimeout)
	defer cancel()
	home, _ := os.UserHomeDir()
	cmd := exec.CommandContext(ctx, resolveYolo(home), "openai-auth", "token")
	cmd.Env = []string{codexBrokerSocket + "=" + n.getenv(codexBrokerSocket)}
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return "", "", errors.New("cannot start yolo openai-auth token")
	}
	data, err := io.ReadAll(io.LimitReader(stdout, nativeMaxBodyBytes+1))
	_ = stdout.Close()
	if cmd.Wait() != nil || err != nil || len(data) > nativeMaxBodyBytes {
		return "", "", errors.New("OpenAI quota broker unavailable; check yolo openai-auth status and the daemon grant")
	}
	var grant struct {
		Token   string `json:"access_token"`
		Type    string `json:"token_type"`
		Account string `json:"account_id"`
		Expires int64  `json:"expires_at"`
	}
	if json.Unmarshal(data, &grant) != nil || grant.Type != "Bearer" || strings.TrimSpace(grant.Token) == "" || strings.TrimSpace(grant.Account) == "" || !time.UnixMilli(grant.Expires).After(n.currentTime()) {
		return "", "", errors.New("invalid or expired OpenAI broker response")
	}
	return grant.Token, grant.Account, nil
}
