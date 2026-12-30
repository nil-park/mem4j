package siwc

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

type AccessTokenResult struct {
	AccessToken     string
	ExpiresAt       time.Time // zero when the token endpoint gave no lifetime
	Refreshed       bool
	RefreshDuration time.Duration
}

func isUnusableRefreshCode(code string) bool {
	switch code {
	case "invalid_grant",
		"invalid_refresh_token",
		"token_expired",
		"refresh_token_expired",
		"refresh_token_invalidated",
		"refresh_token_reused":
		return true
	default:
		return false
	}
}

func (c *Client) EnsureAccessToken(ctx context.Context) (AccessTokenResult, error) {
	creds, exists, err := c.store.Load(ctx)
	if err != nil {
		return AccessTokenResult{}, err
	}
	if !exists || !creds.HasTokens() {
		return AccessTokenResult{}, ErrSignedOut
	}
	if !creds.HasScope(PlanUsageScope) {
		return AccessTokenResult{}, ErrPlanUsageDisabled
	}
	if !creds.needsRefresh(c.Now()) {
		return AccessTokenResult{AccessToken: creds.AccessToken, ExpiresAt: creds.AccessTokenExpiresAt}, nil
	}

	unlock, err := c.store.Lock(ctx)
	if err != nil {
		return AccessTokenResult{}, fmt.Errorf("acquire siwc lock: %w", err)
	}
	defer unlock()

	creds, exists, err = c.store.Load(ctx)
	if err != nil {
		return AccessTokenResult{}, err
	}
	if !exists || !creds.HasTokens() {
		return AccessTokenResult{}, ErrSignedOut
	}
	if !creds.HasScope(PlanUsageScope) {
		return AccessTokenResult{}, ErrPlanUsageDisabled
	}
	if !creds.needsRefresh(c.Now()) {
		return AccessTokenResult{AccessToken: creds.AccessToken, ExpiresAt: creds.AccessTokenExpiresAt}, nil
	}
	if creds.RefreshToken == "" {
		creds.clearTokens()
		if saveErr := c.store.Replace(context.WithoutCancel(ctx), creds); saveErr != nil {
			return AccessTokenResult{}, fmt.Errorf("clear expired siwc credentials: %w", saveErr)
		}
		return AccessTokenResult{}, ErrSignedOut
	}
	if creds.ClientID == "" {
		return AccessTokenResult{}, errors.New("siwc credentials missing client_id")
	}
	if err := ctx.Err(); err != nil {
		return AccessTokenResult{}, err
	}

	// Do not cancel an in-flight refresh when the caller's context ends: the
	// server may already have replaced the refresh token. The replacement must be saved too.
	uncanceled := context.WithoutCancel(ctx)
	refreshCtx, cancel := context.WithTimeout(uncanceled, c.refreshTimeout)
	defer cancel()

	start := time.Now()
	tok, err := c.postRefreshToken(refreshCtx, creds.ClientID, creds.RefreshToken)
	refreshDur := time.Since(start)
	if err != nil {
		var tokErr *tokenEndpointError
		if errors.As(err, &tokErr) && tokErr.signedOut {
			creds.clearTokens()
			if saveErr := c.store.Replace(uncanceled, creds); saveErr != nil {
				return AccessTokenResult{}, fmt.Errorf("%w (clear local tokens: %v)", tokErr, saveErr)
			}
		}
		return AccessTokenResult{}, err
	}

	savedNow := c.Now().UTC()
	creds.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		creds.RefreshToken = tok.RefreshToken
		creds.RefreshTokenSavedAt = savedNow
	}
	if tok.ExpiresIn > 0 {
		creds.AccessTokenExpiresAt = savedNow.Add(time.Duration(tok.ExpiresIn) * time.Second)
	} else {
		creds.AccessTokenExpiresAt = time.Time{}
	}
	if strings.TrimSpace(tok.Scope) != "" {
		creds.Scopes = parseScopes(tok.Scope)
	}
	if err := c.store.Replace(uncanceled, creds); err != nil {
		return AccessTokenResult{}, fmt.Errorf("save refreshed siwc credentials: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return AccessTokenResult{Refreshed: true, RefreshDuration: refreshDur}, err
	}
	return AccessTokenResult{
		AccessToken:     creds.AccessToken,
		ExpiresAt:       creds.AccessTokenExpiresAt,
		Refreshed:       true,
		RefreshDuration: refreshDur,
	}, nil
}

func (c *Client) postRefreshToken(ctx context.Context, clientID, refreshToken string) (tokenResponse, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {refreshToken},
		"resource":      {c.resource},
	}
	tok, err := c.postTokenForm(ctx, form)
	if err != nil {
		var tokErr *tokenEndpointError
		if errors.As(err, &tokErr) && isUnusableRefreshCode(tokErr.code) {
			tokErr.signedOut = true
		}
		return tokenResponse{}, err
	}
	return tok, nil
}
