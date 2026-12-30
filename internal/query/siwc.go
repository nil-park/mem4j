package query

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/nil-park/mem4j/internal/siwc"
)

const SIWCModel = "gpt-6.2-sol"

// CallSIWC leaves token renewal to the caller so that it can have its own time limit.
func CallSIWC(ctx context.Context, client *siwc.Client, accessToken string, in Input) (Result, siwc.ResponsesUsage, error) {
	resp, err := client.StreamResponses(ctx, accessToken, siwc.ResponsesRequest{
		Model:        SIWCModel,
		Instructions: strings.TrimSpace(SystemPrompt),
		Input:        []siwc.InputItem{siwc.InputMessage{Role: "user", Content: BuildInput(in)}},
		Reasoning:    &siwc.ReasoningConfig{Effort: Effort},
		Text: &siwc.TextConfig{
			Format: siwc.TextFormat{
				Type:   "json_schema",
				Name:   "mem4j_query",
				Strict: true,
				Schema: json.RawMessage(Schema),
			},
		},
	})
	if err != nil {
		return Result{}, siwc.ResponsesUsage{}, err
	}
	res, err := ParseOutput(resp.Text, "siwc")
	return res, resp.Usage, err
}
