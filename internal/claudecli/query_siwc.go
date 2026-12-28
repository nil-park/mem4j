package claudecli

import (
	"context"
	"time"

	"github.com/nil-park/mem4j/internal/query"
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

	res, usage, err := query.CallSIWC(callCtx, client, tok.AccessToken, in)
	metrics := CallMetrics{
		Tokens: openAITokenUsage(usage.InputTokens, usage.CachedTokens, 0, usage.OutputTokens),
	}
	return res, metrics, func() {}, err
}
