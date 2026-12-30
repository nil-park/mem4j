package distill

import (
	"context"
	"time"

	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

const (
	modelCallTimeout = 10 * time.Minute
	// The server renews a token when it has 5 minutes left or less, so asking
	// earlier would return the same one.
	tokenRenewBefore = 5 * time.Minute
)

var retryDelays = []time.Duration{5 * time.Second, 20 * time.Second}

// NewChatGPTResponder calls the model with tokens of the user's ChatGPT plan.
func NewChatGPTResponder(client *siwc.Client, newToken func(context.Context) (remote.AccessTokenResponse, error)) Responder {
	var token remote.AccessTokenResponse
	return func(ctx context.Context, req siwc.ResponsesRequest) (siwc.ResponsesResult, int, error) {
		for retries := 0; ; retries++ {
			res, err := func() (siwc.ResponsesResult, error) {
				if time.Until(token.ExpiresAt) <= tokenRenewBefore {
					renewed, err := newToken(ctx)
					if err != nil {
						return siwc.ResponsesResult{}, err
					}
					token = renewed
				}
				callCtx, cancel := context.WithTimeout(ctx, modelCallTimeout)
				defer cancel()
				return client.StreamResponses(callCtx, token.AccessToken, req)
			}()
			if err == nil || retries == len(retryDelays) || !siwc.IsTemporary(err) {
				return res, retries, err
			}
			select {
			case <-ctx.Done():
				return res, retries, ctx.Err()
			case <-time.After(retryDelays[retries]):
			}
		}
	}
}
