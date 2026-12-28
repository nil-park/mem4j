package siwc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

func (c *Client) BeginLogin(ctx context.Context) (Registration, error) {
	var creds Credentials
	err := c.withLock(ctx, func() error {
		loaded, exists, err := c.store.Load(ctx)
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
			if err := c.store.Save(ctx, creds); err != nil {
				return fmt.Errorf("save host ID: %w", err)
			}
		}
		return nil
	})
	return Registration{
		HostID:       creds.ExtAgentHostID,
		ClientID:     creds.ClientID,
		Subject:      creds.Subject,
		NeedsConsent: creds.NeedsConsent,
	}, err
}

func (c *Client) SaveClientID(ctx context.Context, clientID string) error {
	return c.withLock(ctx, func() error {
		current, exists, err := c.store.Load(ctx)
		if err != nil {
			return err
		}
		if exists && current.HasTokens() {
			return errors.New("credentials changed during sign-in")
		}
		if exists && current.ClientID != "" && current.ClientID != clientID {
			return errors.New("saved client_id changed during sign-in")
		}
		if current.ExtAgentHostID == "" {
			return errors.New("sign-in was not started")
		}
		current.ClientID = clientID
		current.clearTokens()
		if err := c.store.Save(ctx, current); err != nil {
			return fmt.Errorf("save issued client_id: %w", err)
		}
		return nil
	})
}

func (c *Client) FinishLogin(ctx context.Context, login LoginResult) (Status, error) {
	scopes := parseScopes(login.Scope)
	now := c.Now().UTC()
	var saved Credentials
	err := c.withLock(ctx, func() error {
		current, exists, err := c.store.Load(ctx)
		if err != nil {
			return err
		}
		if current.ExtAgentHostID == "" {
			return errors.New("sign-in was not started")
		}
		if exists && current.ClientID != "" && current.ClientID != login.ClientID {
			return errors.New("saved client_id changed during sign-in")
		}
		if exists && current.Subject != "" && current.Subject != login.Subject {
			return errors.New("signed-in account does not match the saved account")
		}

		if !slices.Contains(scopes, PlanUsageScope) {
			if exists && current.HasTokens() {
				return ErrPlanUsageDisabled
			}
			pending := current
			pending.ClientID = login.ClientID
			pending.Issuer = login.Issuer
			pending.Subject = login.Subject
			pending.NeedsConsent = true
			pending.clearTokens()
			if err := c.store.Save(ctx, pending); err != nil {
				return fmt.Errorf("save client registration: %w", err)
			}
			return ErrPlanUsageDisabled
		}

		next := Credentials{
			ExtAgentHostID: current.ExtAgentHostID,
			ClientID:       login.ClientID,
			Issuer:         login.Issuer,
			Subject:        login.Subject,
			Email:          login.Email,
			AccessToken:    login.AccessToken,
			RefreshToken:   login.RefreshToken,
			Scopes:         scopes,
		}
		if login.ExpiresIn > 0 {
			next.AccessTokenExpiresAt = now.Add(time.Duration(login.ExpiresIn) * time.Second)
		}
		if login.RefreshToken != "" {
			next.RefreshTokenSavedAt = now
		}
		if err := c.store.Save(ctx, next); err != nil {
			return fmt.Errorf("save siwc credentials: %w", err)
		}
		saved = next
		return nil
	})
	if err != nil {
		return Status{}, err
	}
	return saved.Status(), nil
}
