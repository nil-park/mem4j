package claudecli

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

const DisableAllHooksSettings = `{"disableAllHooks":true}`

type CacheCreationUsage struct {
	Ephemeral5mInputTokens int `json:"ephemeral_5m_input_tokens,omitempty"`
	Ephemeral1hInputTokens int `json:"ephemeral_1h_input_tokens,omitempty"`
}

type TokenUsage struct {
	InputTokens              int                 `json:"input_tokens,omitempty"`
	CacheCreationInputTokens int                 `json:"cache_creation_input_tokens,omitempty"`
	CacheCreation            *CacheCreationUsage `json:"cache_creation,omitempty"`
	CacheReadInputTokens     int                 `json:"cache_read_input_tokens,omitempty"`
	OutputTokens             int                 `json:"output_tokens,omitempty"`
}

func (u TokenUsage) IsZero() bool {
	return u.InputTokens == 0 && u.CacheCreationInputTokens == 0 &&
		u.CacheCreation5m() == 0 && u.CacheCreation1h() == 0 &&
		u.CacheReadInputTokens == 0 && u.OutputTokens == 0
}

func (u TokenUsage) CacheCreation5m() int {
	if u.CacheCreation != nil {
		return u.CacheCreation.Ephemeral5mInputTokens
	}
	return 0
}

func (u TokenUsage) CacheCreation1h() int {
	if u.CacheCreation != nil && (u.CacheCreation.Ephemeral5mInputTokens > 0 || u.CacheCreation.Ephemeral1hInputTokens > 0) {
		return u.CacheCreation.Ephemeral1hInputTokens
	}
	return u.CacheCreationInputTokens
}

type CallMetrics struct {
	Tokens  TokenUsage
	CostUSD float64
}

type cliEnvelope struct {
	Type         string      `json:"type"`
	IsError      bool        `json:"is_error"`
	Result       string      `json:"result"`
	Usage        *TokenUsage `json:"usage"`
	TotalCostUSD float64     `json:"total_cost_usd"`
}

func (e cliEnvelope) metrics() CallMetrics {
	m := CallMetrics{CostUSD: e.TotalCostUSD}
	if e.Usage != nil {
		m.Tokens = *e.Usage
	}
	return m
}

func runClaude(ctx context.Context, args []string, stdin string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return nil, fmt.Errorf("run claude: %w: %s", err, errMsg)
		}
		return nil, fmt.Errorf("run claude: %w", err)
	}
	return stdout.Bytes(), nil
}
