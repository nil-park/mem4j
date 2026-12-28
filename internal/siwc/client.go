package siwc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxErrorBodyBytes     = 16 * 1024
	maxTokenBodyBytes     = 1024 * 1024
	maxDiscoveryBodyBytes = 256 * 1024
)

var defaultHTTPClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type Client struct {
	ResponsesURL string
	HTTPClient   *http.Client
	Now          func() time.Time

	store          Store
	logins         LoginStore
	issuer         string
	authorizeURL   string
	tokenURL       string
	resource       string
	refreshTimeout time.Duration
	loginTimeout   time.Duration
	revokeTimeout  time.Duration
}

// NewLoginClient returns a client that can only Login.
func NewLoginClient(logins LoginStore) *Client {
	c := NewClientWithStore(nil)
	c.logins = logins
	return c
}

func NewClientWithStore(store Store) *Client {
	c := &Client{
		ResponsesURL:   defaultResponsesURL,
		HTTPClient:     defaultHTTPClient,
		Now:            time.Now,
		store:          store,
		issuer:         defaultIssuer,
		authorizeURL:   defaultAuthorizeURL,
		tokenURL:       defaultTokenURL,
		resource:       defaultResource,
		refreshTimeout: defaultRefreshTimeout,
		loginTimeout:   defaultLoginTimeout,
		revokeTimeout:  defaultRevokeTimeout,
	}
	c.logins = c
	return c
}

type tokenEndpointError struct {
	status    int
	code      string
	signedOut bool
}

func (e *tokenEndpointError) Error() string {
	if e.code != "" {
		return fmt.Sprintf("token endpoint returned HTTP %d: %s", e.status, e.code)
	}
	return fmt.Sprintf("token endpoint returned HTTP %d", e.status)
}

func (e *tokenEndpointError) Unwrap() error {
	if e.signedOut {
		return ErrSignedOut
	}
	return nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
}

func (c *Client) postTokenForm(ctx context.Context, form url.Values) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, errors.New("build token request failed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("token request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenBodyBytes))
	if err != nil {
		return tokenResponse{}, errors.New("read token response failed")
	}
	if resp.StatusCode != http.StatusOK {
		return tokenResponse{}, &tokenEndpointError{
			status: resp.StatusCode,
			code:   parseTokenErrorCode(body),
		}
	}
	var tok tokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		return tokenResponse{}, errors.New("parse token response failed")
	}
	if tok.AccessToken == "" {
		return tokenResponse{}, errors.New("token response missing access_token")
	}
	return tok, nil
}

func parseTokenErrorCode(body []byte) string {
	var top struct {
		Error json.RawMessage `json:"error"`
		Code  string          `json:"code"`
	}
	if err := json.Unmarshal(body, &top); err != nil {
		return ""
	}
	if len(top.Error) > 0 {
		var errStr string
		if err := json.Unmarshal(top.Error, &errStr); err == nil {
			return sanitizeErrorCode(errStr)
		}
		var errObj struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(top.Error, &errObj); err == nil && errObj.Code != "" {
			return sanitizeErrorCode(errObj.Code)
		}
	}
	return sanitizeErrorCode(top.Code)
}

func sanitizeErrorCode(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 64 {
		s = s[:64]
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
			ch == '_' || ch == '-' || ch == '.' || ch == ':' {
			b.WriteByte(ch)
		}
	}
	return b.String()
}
