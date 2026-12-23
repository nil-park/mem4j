package siwc

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/localfile"
)

const (
	defaultIssuer       = "https://auth.openai.com"
	defaultAuthorizeURL = "https://auth.openai.com/api/accounts/authorize"
	defaultTokenURL     = "https://auth.openai.com/api/accounts/oauth/token"
	defaultResource     = "https://api.openai.com/v1"
	defaultResponsesURL = "https://api.openai.com/v1/responses"

	dynamicClientID      = "dynamic_agent_client"
	agentNameHint        = "mem4j"
	PlanUsageScope       = "chatgpt.tokens.use.direct"
	defaultScopes        = "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"
	callbackPath         = "/auth/callback"
	pingModel            = "gpt-6.2-sol"
	refreshLeadTime      = 5 * time.Minute
	refreshTokenLifetime = 30 * 24 * time.Hour

	defaultRefreshTimeout = 10 * time.Second
	defaultLockMaxWait    = 15 * time.Second
	defaultLockStaleAge   = 60 * time.Second
	defaultLoginTimeout   = 5 * time.Minute
	defaultRevokeTimeout  = 10 * time.Second
)

var (
	// ErrSignedOut marks credentials that are absent, cleared, or rejected
	// by the token endpoint as unusable.
	ErrSignedOut         = errors.New("not signed in to ChatGPT")
	ErrPlanUsageDisabled = errors.New("ChatGPT plan usage scope (chatgpt.tokens.use.direct) was not granted")
)

// NeedsSignIn reports whether err means the user must sign in again.
func NeedsSignIn(err error) bool {
	return errors.Is(err, ErrSignedOut) || errors.Is(err, ErrPlanUsageDisabled)
}

// Credentials stores one ChatGPT sign-in state without persisting the ID token.
type Credentials struct {
	ExtAgentHostID       string    `json:"ext_agent_host_id"`
	ClientID             string    `json:"client_id,omitempty"`
	Issuer               string    `json:"issuer,omitempty"`
	Subject              string    `json:"subject,omitempty"`
	Email                string    `json:"email,omitempty"`
	AccessToken          string    `json:"access_token,omitempty"`
	RefreshToken         string    `json:"refresh_token,omitempty"`
	Scopes               []string  `json:"scopes,omitempty"`
	AccessTokenExpiresAt time.Time `json:"access_token_expires_at,omitzero"`
	RefreshTokenSavedAt  time.Time `json:"refresh_token_saved_at,omitzero"`
	NeedsConsent         bool      `json:"needs_consent,omitempty"`
}

func (c Credentials) HasTokens() bool {
	return c.AccessToken != "" || c.RefreshToken != ""
}

func (c Credentials) HasScope(scope string) bool {
	return slices.Contains(c.Scopes, scope)
}

func (c Credentials) LoginExpiresAt() time.Time {
	if c.RefreshTokenSavedAt.IsZero() {
		return time.Time{}
	}
	return c.RefreshTokenSavedAt.Add(refreshTokenLifetime)
}

func (c Credentials) needsRefresh(now time.Time) bool {
	if c.AccessToken == "" || c.AccessTokenExpiresAt.IsZero() {
		return true
	}
	return !now.Add(refreshLeadTime).Before(c.AccessTokenExpiresAt)
}

func (c *Credentials) clearTokens() {
	c.AccessToken = ""
	c.RefreshToken = ""
	c.Scopes = nil
	c.AccessTokenExpiresAt = time.Time{}
	c.RefreshTokenSavedAt = time.Time{}
}

func DefaultCredentialsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "mem4j", ".secrets", "siwc.json"), nil
}

func LoadCredentials(path string) (Credentials, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Credentials{}, false, nil
		}
		return Credentials{}, false, fmt.Errorf("read siwc credentials: %w", err)
	}
	var creds Credentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return Credentials{}, true, fmt.Errorf("parse siwc credentials: %w", err)
	}
	return creds, true, nil
}

func saveCredentials(path string, creds Credentials) error {
	return localfile.WriteJSONAtomic(path, ".siwc-*.tmp", creds)
}

func newHostID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate host ID: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("urn:uuid:%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func parseScopes(raw string) []string {
	var out []string
	for _, s := range strings.Fields(raw) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
