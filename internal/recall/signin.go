package recall

import (
	"errors"

	"github.com/nil-park/mem4j/internal/siwc"
)

// SignInState tells the client whether the user has to sign in to ChatGPT again.
type SignInState string

const (
	SignedIn          SignInState = "ok"
	SignedOut         SignInState = "signed_out"
	PlanUsageDisabled SignInState = "plan_usage_disabled"
	SignInUnknown     SignInState = "error"
)

func SignInStateOf(err error) SignInState {
	switch {
	case err == nil:
		return SignedIn
	case errors.Is(err, siwc.ErrPlanUsageDisabled):
		return PlanUsageDisabled
	case errors.Is(err, siwc.ErrSignedOut):
		return SignedOut
	default:
		return SignInUnknown
	}
}

func (s SignInState) NeedsSignIn() bool {
	return s == SignedOut || s == PlanUsageDisabled
}

type TokenUsage struct {
	Input     int
	CacheRead int
	Output    int
}

func queryTokenUsage(u siwc.ResponsesUsage) *TokenUsage {
	if u == (siwc.ResponsesUsage{}) {
		return nil
	}
	cached := max(u.CachedTokens, 0)
	return &TokenUsage{Input: max(u.InputTokens-cached, 0), CacheRead: cached, Output: max(u.OutputTokens, 0)}
}
