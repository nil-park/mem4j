package siwc

import (
	"context"
	"time"
)

// LoginStore saves each step of a browser sign-in. The program that opens the
// browser and the one that keeps the tokens can be on different machines.
type LoginStore interface {
	BeginLogin(ctx context.Context) (Registration, error)
	SaveClientID(ctx context.Context, clientID string) error
	FinishLogin(ctx context.Context, login LoginResult) (Status, error)
}

// Registration holds what an authorization request needs and no tokens.
type Registration struct {
	HostID       string
	ClientID     string
	Subject      string
	NeedsConsent bool
}

type LoginResult struct {
	ClientID     string
	Issuer       string
	Subject      string
	Email        string
	AccessToken  string
	RefreshToken string
	Scope        string
	ExpiresIn    int64
}

// Status describes a sign-in without its tokens.
type Status struct {
	SignedIn             bool
	Email                string
	NeedsConsent         bool
	PlanUsage            bool
	LoginExpiresAt       time.Time
	AccessTokenExpiresAt time.Time
}

func (c Credentials) Status() Status {
	return Status{
		SignedIn:             c.HasTokens(),
		Email:                c.Email,
		NeedsConsent:         c.NeedsConsent,
		PlanUsage:            c.HasScope(PlanUsageScope),
		LoginExpiresAt:       c.LoginExpiresAt(),
		AccessTokenExpiresAt: c.AccessTokenExpiresAt,
	}
}

func (c *Client) Status(ctx context.Context) (Status, error) {
	creds, _, err := c.store.Load(ctx)
	return creds.Status(), err
}
