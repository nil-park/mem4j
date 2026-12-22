package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/claudecli"
)

const (
	decisionModel         = "gemini-decision-2"
	decisionNoulThreshold = 0.4
	decisionInputPerM     = 0.10
	decisionHTTPTimeout   = 10 * time.Second
	maxDecisionRespBytes  = 4 << 20
	maxDecisionCandidates = 100
	decisionFallbackLimit = 3
)

var decisionRetryDelay = 500 * time.Millisecond

type decisionCandidate struct {
	TypedKey   string
	Title      string
	Entities   []string
	OccurredAt string
	Body       string
}

type decisionResult struct {
	Scores       map[string]float64
	InputTokens  int
	OutputTokens int
	CostUSD      float64
}

type decisionQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
}

type decisionRequest struct {
	Model     string                      `json:"model"`
	Input     string                      `json:"input"`
	Questions map[string]decisionQuestion `json:"questions"`
}

type decisionAnswer struct {
	Type       string  `json:"type"`
	Noul       float64 `json:"noul"`
	Confidence float64 `json:"confidence"`
}

type decisionUsage struct {
	TotalInputTokens  int `json:"total_input_tokens"`
	TotalOutputTokens int `json:"total_output_tokens"`
	TotalTokens       int `json:"total_tokens"`
}

type decisionPromptFeedback struct {
	BlockReason        string `json:"block_reason"`
	BlockReasonMessage string `json:"block_reason_message"`
}

type decisionResponse struct {
	Answers        map[string]decisionAnswer `json:"answers"`
	Usage          *decisionUsage            `json:"usage"`
	PromptFeedback *decisionPromptFeedback   `json:"prompt_feedback"`
}

func buildDecisionInput(workingDir string, turns []claudecli.QueryTurn, prompt string) string {
	var b strings.Builder
	b.WriteString("<working_directory>")
	b.WriteString(workingDir)
	b.WriteString("</working_directory>\n<recent_turns>\n")
	for _, t := range turns {
		b.WriteString("<user>")
		b.WriteString(t.User)
		b.WriteString("</user>\n")
		if strings.TrimSpace(t.Assistant) != "" {
			b.WriteString("<assistant>")
			b.WriteString(t.Assistant)
			b.WriteString("</assistant>\n")
		}
	}
	b.WriteString("</recent_turns>\n<current_user_prompt>")
	b.WriteString(prompt)
	b.WriteString("</current_user_prompt>")
	return b.String()
}

func buildDecisionQuestions(candidates []decisionCandidate) (map[string]decisionQuestion, map[string]string) {
	questions := make(map[string]decisionQuestion, len(candidates))
	idToKey := make(map[string]string, len(candidates))
	for i, c := range candidates {
		// Question keys must match [A-Za-z0-9_-]+ and stay within 64 ASCII bytes.
		qid := fmt.Sprintf("c%d", i)
		idToKey[qid] = c.TypedKey
		questions[qid] = decisionQuestion{
			Type: "noul",
			Instructions: "Would this memory card be genuinely useful for responding to the current user prompt, given the conversation?\n" +
				"Title: " + c.Title + "\n" +
				"Entities: " + strings.Join(c.Entities, ", ") + "\n" +
				"Date: " + c.OccurredAt + "\n" +
				"Body: " + c.Body,
		}
	}
	return questions, idToKey
}

func decisionCostUSD(inputTokens int) float64 {
	return float64(inputTokens) * decisionInputPerM / 1_000_000.0
}

func isRetryableDecisionStatus(code int) bool {
	return code == http.StatusTooManyRequests || (code >= 500 && code <= 599)
}

func (v *vertexEmbedder) Decide(ctx context.Context, input string, candidates []decisionCandidate) (decisionResult, error) {
	if len(candidates) == 0 {
		return decisionResult{}, nil
	}
	questions, idToKey := buildDecisionQuestions(candidates)
	payload, err := json.Marshal(decisionRequest{
		Model:     decisionModel,
		Input:     input,
		Questions: questions,
	})
	if err != nil {
		return decisionResult{}, fmt.Errorf("encode decision request: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(decisionRetryDelay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return decisionResult{}, ctx.Err()
			}
		}
		res, retryable, err := v.decideOnce(ctx, payload, idToKey)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !retryable {
			return decisionResult{}, err
		}
	}
	return decisionResult{}, lastErr
}

func (v *vertexEmbedder) decideOnce(ctx context.Context, payload []byte, idToKey map[string]string) (decisionResult, bool, error) {
	reqCtx, cancel := context.WithTimeout(ctx, decisionHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, v.decisionEndpoint, bytes.NewReader(payload))
	if err != nil {
		return decisionResult{}, false, fmt.Errorf("build decision request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := v.client.Do(req)
	if err != nil {
		return decisionResult{}, false, fmt.Errorf("call Vertex AI decisions: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDecisionRespBytes))
	if err != nil {
		return decisionResult{}, false, fmt.Errorf("read decision response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		return decisionResult{}, isRetryableDecisionStatus(resp.StatusCode),
			fmt.Errorf("Vertex AI decisions HTTP %d: %s", resp.StatusCode, msg)
	}
	var parsed decisionResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return decisionResult{}, false, fmt.Errorf("decode decision response: %w", err)
	}
	if parsed.PromptFeedback != nil && parsed.PromptFeedback.BlockReason != "" {
		msg := parsed.PromptFeedback.BlockReason
		if parsed.PromptFeedback.BlockReasonMessage != "" {
			msg += ": " + parsed.PromptFeedback.BlockReasonMessage
		}
		return decisionResult{}, false, fmt.Errorf("Vertex AI decisions blocked input: %s", msg)
	}
	if len(parsed.Answers) == 0 {
		return decisionResult{}, false, errors.New("Vertex AI decisions returned empty answers")
	}

	scores := make(map[string]float64, len(parsed.Answers))
	for qid, ans := range parsed.Answers {
		if tk, ok := idToKey[qid]; ok {
			scores[tk] = ans.Noul
		}
	}
	if len(scores) == 0 {
		return decisionResult{}, false, errors.New("Vertex AI decisions returned no matching question answers")
	}
	var inTok, outTok int
	if parsed.Usage != nil {
		inTok = parsed.Usage.TotalInputTokens
		outTok = parsed.Usage.TotalOutputTokens
	}
	return decisionResult{
		Scores:       scores,
		InputTokens:  inTok,
		OutputTokens: outTok,
		CostUSD:      decisionCostUSD(inTok),
	}, false, nil
}
