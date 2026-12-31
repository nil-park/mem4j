package recall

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

	"github.com/nil-park/mem4j/internal/query"
)

const (
	DecisionModel         = "gemini-decision-2"
	DecisionThreshold     = 0.4 // memories that score lower are dropped
	DecisionInputPerM     = 0.10
	decisionHTTPTimeout   = 10 * time.Second
	maxDecisionRespBytes  = 4 << 20
	maxDecisionCandidates = 100
	decisionFallbackLimit = 3
	decisionsEndpointFmt  = "https://aiplatform.googleapis.com/v1beta1/projects/%s/locations/global/decisions"
)

var decisionRetryDelay = 500 * time.Millisecond

// Decider needs a client that attaches Google credentials.
type Decider struct {
	Endpoint string
	Client   *http.Client
}

func NewDecider(client *http.Client, projectID string) *Decider {
	return &Decider{Endpoint: fmt.Sprintf(decisionsEndpointFmt, projectID), Client: client}
}

type DecisionCandidate struct {
	TypedKey   string
	Title      string
	Entities   []string
	OccurredAt string
	Body       string
}

type DecisionResult struct {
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

func buildDecisionInput(workingDir string, turns []query.Turn, prompt string) string {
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

func buildDecisionQuestions(candidates []DecisionCandidate) (map[string]decisionQuestion, map[string]string) {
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
	return float64(inputTokens) * DecisionInputPerM / 1_000_000.0
}

func isRetryableDecisionStatus(code int) bool {
	return code == http.StatusTooManyRequests || (code >= 500 && code <= 599)
}

func (d *Decider) Decide(ctx context.Context, input string, candidates []DecisionCandidate) (DecisionResult, error) {
	if len(candidates) == 0 {
		return DecisionResult{}, nil
	}
	questions, idToKey := buildDecisionQuestions(candidates)
	payload, err := json.Marshal(decisionRequest{
		Model:     DecisionModel,
		Input:     input,
		Questions: questions,
	})
	if err != nil {
		return DecisionResult{}, fmt.Errorf("encode decision request: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(decisionRetryDelay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return DecisionResult{}, ctx.Err()
			}
		}
		res, retryable, err := d.decideOnce(ctx, payload, idToKey)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !retryable {
			return DecisionResult{}, err
		}
	}
	return DecisionResult{}, lastErr
}

func (d *Decider) decideOnce(ctx context.Context, payload []byte, idToKey map[string]string) (DecisionResult, bool, error) {
	reqCtx, cancel := context.WithTimeout(ctx, decisionHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, d.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return DecisionResult{}, false, fmt.Errorf("build decision request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := d.Client.Do(req)
	if err != nil {
		return DecisionResult{}, false, fmt.Errorf("call Vertex AI decisions: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDecisionRespBytes))
	if err != nil {
		return DecisionResult{}, false, fmt.Errorf("read decision response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		return DecisionResult{}, isRetryableDecisionStatus(resp.StatusCode),
			fmt.Errorf("Vertex AI decisions HTTP %d: %s", resp.StatusCode, msg)
	}
	var parsed decisionResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return DecisionResult{}, false, fmt.Errorf("decode decision response: %w", err)
	}
	if parsed.PromptFeedback != nil && parsed.PromptFeedback.BlockReason != "" {
		msg := parsed.PromptFeedback.BlockReason
		if parsed.PromptFeedback.BlockReasonMessage != "" {
			msg += ": " + parsed.PromptFeedback.BlockReasonMessage
		}
		return DecisionResult{}, false, fmt.Errorf("Vertex AI decisions blocked input: %s", msg)
	}
	if len(parsed.Answers) == 0 {
		return DecisionResult{}, false, errors.New("Vertex AI decisions returned empty answers")
	}

	scores := make(map[string]float64, len(parsed.Answers))
	for qid, ans := range parsed.Answers {
		if tk, ok := idToKey[qid]; ok {
			scores[tk] = ans.Noul
		}
	}
	if len(scores) == 0 {
		return DecisionResult{}, false, errors.New("Vertex AI decisions returned no matching question answers")
	}
	var inTok, outTok int
	if parsed.Usage != nil {
		inTok = parsed.Usage.TotalInputTokens
		outTok = parsed.Usage.TotalOutputTokens
	}
	return DecisionResult{
		Scores:       scores,
		InputTokens:  inTok,
		OutputTokens: outTok,
		CostUSD:      decisionCostUSD(inTok),
	}, false, nil
}
