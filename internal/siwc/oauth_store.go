package siwc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nil-park/mem4j/internal/localfile"
)

func (c *Client) ensureHostID(ctx context.Context) (Credentials, error) {
	var creds Credentials
	err := localfile.WithLockContext(ctx, c.credsPath, c.lockMaxWait, c.lockStaleAge, func() error {
		loaded, exists, err := LoadCredentials(c.credsPath)
		if err != nil {
			return err
		}
		creds = loaded
		if !exists || creds.ExtAgentHostID == "" {
			hostID, err := newHostID()
			if err != nil {
				return err
			}
			creds.ExtAgentHostID = hostID
			if err := saveCredentials(c.credsPath, creds); err != nil {
				return fmt.Errorf("save host ID: %w", err)
			}
		}
		return nil
	})
	return creds, err
}

func (c *Client) saveIssuedClientID(ctx context.Context, hostID, issuedClientID string) error {
	return localfile.WithLockContext(ctx, c.credsPath, c.lockMaxWait, c.lockStaleAge, func() error {
		current, exists, err := LoadCredentials(c.credsPath)
		if err != nil {
			return err
		}
		if exists && current.HasTokens() {
			return errors.New("credentials changed during sign-in")
		}
		if exists && current.ClientID != "" && current.ClientID != issuedClientID {
			return errors.New("saved client_id changed during sign-in")
		}
		if current.ExtAgentHostID == "" {
			current.ExtAgentHostID = hostID
		}
		current.ClientID = issuedClientID
		current.clearTokens()
		if err := saveCredentials(c.credsPath, current); err != nil {
			return fmt.Errorf("save issued client_id: %w", err)
		}
		return nil
	})
}

func (c *Client) saveLoginResult(ctx context.Context, fallbackHostID, issuedClientID string, claims idTokenClaims, tok tokenResponse, now time.Time) (Credentials, error) {
	scopes := parseScopes(tok.Scope)
	var saved Credentials
	err := localfile.WithLockContext(ctx, c.credsPath, c.lockMaxWait, c.lockStaleAge, func() error {
		current, exists, err := LoadCredentials(c.credsPath)
		if err != nil {
			return err
		}
		hostID := fallbackHostID
		if exists && current.ExtAgentHostID != "" {
			hostID = current.ExtAgentHostID
		}
		if exists && current.ClientID != "" && current.ClientID != issuedClientID {
			return errors.New("saved client_id changed during sign-in")
		}
		if exists && current.Subject != "" && current.Subject != claims.subject {
			return errors.New("signed-in account does not match the saved account")
		}

		if !slices.Contains(scopes, PlanUsageScope) {
			if exists && current.HasTokens() {
				return errPlanUsageDisabled
			}
			pending := current
			pending.ExtAgentHostID = hostID
			pending.ClientID = issuedClientID
			pending.Issuer = claims.issuer
			pending.Subject = claims.subject
			pending.NeedsConsent = true
			pending.clearTokens()
			if err := saveCredentials(c.credsPath, pending); err != nil {
				return fmt.Errorf("save client registration: %w", err)
			}
			return errPlanUsageDisabled
		}

		next := Credentials{
			ExtAgentHostID: hostID,
			ClientID:       issuedClientID,
			Issuer:         claims.issuer,
			Subject:        claims.subject,
			Email:          claims.email,
			AccessToken:    tok.AccessToken,
			RefreshToken:   tok.RefreshToken,
			Scopes:         scopes,
		}
		if tok.ExpiresIn > 0 {
			next.AccessTokenExpiresAt = now.Add(time.Duration(tok.ExpiresIn) * time.Second)
		}
		if tok.RefreshToken != "" {
			next.RefreshTokenSavedAt = now
		}
		if err := saveCredentials(c.credsPath, next); err != nil {
			return fmt.Errorf("save siwc credentials: %w", err)
		}
		saved = next
		return nil
	})
	if err != nil {
		return Credentials{}, err
	}
	return saved, nil
}
