package claudecli

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/siwc"
)

// RunSIWCQuery invokes the OpenAI Responses API directly using the stored
// Sign in with ChatGPT credentials. Errors wrap siwc.ErrSignedOut when the
// user is signed out or the refresh token is unusable.
func RunSIWCQuery(ctx context.Context, in QueryInput) (QueryResult, CallMetrics, func(), error) {
	credsPath, err := siwc.DefaultCredentialsPath()
	if err != nil {
		return QueryResult{}, CallMetrics{}, func() {}, err
	}
	return runSIWCQueryWithClient(ctx, siwc.NewClient(credsPath), in, QueryTimeout)
}

func runSIWCQueryWithClient(ctx context.Context, client *siwc.Client, in QueryInput, timeout time.Duration) (QueryResult, CallMetrics, func(), error) {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tok, err := client.EnsureAccessToken(callCtx)
	if err != nil {
		return QueryResult{}, CallMetrics{}, func() {}, err
	}

	req := siwc.ResponsesRequest{
		Model:        CodexQueryModel,
		Instructions: strings.TrimSpace(querySystemPrompt),
		Input:        []siwc.InputMessage{{Role: "user", Content: BuildQueryInput(in)}},
		Reasoning:    &siwc.ReasoningConfig{Effort: QueryEffort},
		Text: &siwc.TextConfig{
			Format: siwc.TextFormat{
				Type:   "json_schema",
				Name:   "mem4j_query",
				Strict: true,
				Schema: json.RawMessage(codexQuerySchema),
			},
		},
	}
	resp, err := client.StreamResponses(callCtx, tok.AccessToken, req)
	if err != nil {
		return QueryResult{}, CallMetrics{}, func() {}, err
	}
	metrics := CallMetrics{
		Tokens: openAITokenUsage(resp.Usage.InputTokens, resp.Usage.CachedTokens, 0, resp.Usage.OutputTokens),
	}
	res, err := parseQueryOutput(resp.Text, "siwc")
	return res, metrics, func() {}, err
}
