// Package remote is the protocol between the mem4j CLI and its server.
// Both sides are built from the same commit, so messages are not versioned.
package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/siwc"
)

const (
	PromptRecallPath   = "/v1/prompt-recall"
	SessionContextPath = "/v1/session-context"
	SignInCheckPath    = "/v1/siwc/check"
	SIWCStatusPath     = "/v1/siwc/status"
	SIWCPingPath       = "/v1/siwc/ping"
	SIWCLogoutPath     = "/v1/siwc/logout"
	AccessTokenPath    = "/v1/siwc/access-token"
	LoginBeginPath     = "/v1/siwc/login/begin"
	LoginClientPath    = "/v1/siwc/login/client"
	LoginFinishPath    = "/v1/siwc/login/finish"
	ConversationPath   = "/v1/conversation"
	InjectionsPath     = "/v1/injections"

	MaxRequestBytes = 4 << 20
	// MaxConversationBytes allows about 16 MB of compressed text in base64.
	MaxConversationBytes = 22 << 20

	maxResponseBytes = 16 << 20
	// requestTimeout is a last resort for callers without a deadline. It is
	// longer than the time the server allows itself.
	requestTimeout = time.Minute
)

// ErrSetup marks problems that the user has to fix in the local settings.
var ErrSetup = errors.New("mem4j server is not set up")

var errAPIKeyRejected = fmt.Errorf("%w: the server rejected the API key", ErrSetup)

type RecallRequest struct {
	recall.Input
	Harness   conversation.Harness
	SessionID string
	// RecallID ties the server's records to the hook run.
	RecallID string
	// TimeoutMs is the time the caller can still wait.
	TimeoutMs int64
}

type SessionContextRequest struct {
	Scopes []string
}

type SessionContext struct {
	// Instructions are the merged ones that apply to the requested scopes.
	Instructions []graph.Instruction
	AllScopes    []graph.Scope
	Entities     []graph.Entity
}

// SaveConversationRequest carries a whole session, which replaces the saved one.
type SaveConversationRequest struct {
	Harness   conversation.Harness
	SessionID string
	// ReadAt is when the transcript was opened. A request is ignored unless it
	// is newer than the saved conversation.
	ReadAt       time.Time
	Prompts      int
	RulesVersion int
	WorkDirs     []string
	Data         []byte // conversation.Conversation.Encode
}

type SaveConversationResponse struct {
	// Outdated means that a newer version was already saved.
	Outdated bool
}

// MaxInjections is the most injections in one request. It keeps requests well
// below MaxRequestBytes.
const MaxInjections = 20

type SaveInjectionsRequest struct {
	Harness    conversation.Harness
	SessionID  string
	Injections []Injection
}

// Injection is what one hook run put into a session.
type Injection struct {
	RecallID   string
	Time       time.Time
	HookEvent  string
	DurationMs int64
	// Error is set even when only a part failed and Text is not empty.
	Error string
	// Text is what the transcript shows, so it can be cut by the harness.
	Text string
	// CutFile is the name of the file where the harness saved the whole text.
	CutFile             string
	InstructionsOmitted bool
	// PromptID is the ID of the prompt in the saved conversation.
	PromptID string
	// Cancelled means that the prompt never became a part of the conversation.
	Cancelled bool
}

type SignInCheck struct {
	State recall.SignInState
	Error string
}

type SaveClientIDRequest struct {
	ClientID string
}

type PingResponse struct {
	Model           string
	Elapsed         time.Duration
	Refreshed       bool
	RefreshDuration time.Duration
}

// AccessTokenResponse lets a job call ChatGPT itself. The server keeps the
// refresh token, so the job has to ask again before ExpiresAt.
type AccessTokenResponse struct {
	AccessToken string
	ExpiresAt   time.Time
}

type LogoutResponse struct {
	AlreadySignedOut    bool
	RevocationConfirmed bool
	RevocationSkipped   bool
	RevocationError     string
}

// Failure is the body of every error response behind the API key check.
type Failure struct {
	Error  string
	SignIn recall.SignInState
}

type Client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

func DefaultAPIKeyPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "mem4j", ".secrets", "api-key.txt"), nil
}

func NewClient(serverURL, apiKeyPath string) (*Client, error) {
	if strings.TrimSpace(serverURL) == "" {
		return nil, fmt.Errorf("%w: default.serverUrl is missing in config.json", ErrSetup)
	}
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || u.Host == "" || (u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "127.0.0.1")) {
		return nil, fmt.Errorf("%w: default.serverUrl must be an https address", ErrSetup)
	}
	raw, err := os.ReadFile(apiKeyPath)
	if err != nil {
		return nil, fmt.Errorf("%w: read API key: %w", ErrSetup, err)
	}
	key := strings.TrimSpace(string(raw))
	if key == "" {
		return nil, fmt.Errorf("%w: API key file %s is empty", ErrSetup, apiKeyPath)
	}
	return &Client{
		baseURL: strings.TrimRight(u.String(), "/"),
		apiKey:  key,
		http: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (c *Client) PromptRecall(ctx context.Context, req RecallRequest) (recall.Output, error) {
	if deadline, ok := ctx.Deadline(); ok {
		req.TimeoutMs = time.Until(deadline).Milliseconds()
	}
	var out recall.Output
	err := c.post(ctx, PromptRecallPath, req, &out)
	return out, err
}

func (c *Client) SessionContext(ctx context.Context, scopes []string) (SessionContext, error) {
	var out SessionContext
	err := c.post(ctx, SessionContextPath, SessionContextRequest{Scopes: scopes}, &out)
	return out, err
}

func (c *Client) SaveConversation(ctx context.Context, in SaveConversationRequest) (SaveConversationResponse, error) {
	var out SaveConversationResponse
	err := c.post(ctx, ConversationPath, in, &out)
	return out, err
}

func (c *Client) SaveInjections(ctx context.Context, in SaveInjectionsRequest) error {
	return c.post(ctx, InjectionsPath, in, nil)
}

func (c *Client) CheckSignIn(ctx context.Context) (SignInCheck, error) {
	var out SignInCheck
	err := c.post(ctx, SignInCheckPath, nil, &out)
	return out, err
}

func (c *Client) SIWCStatus(ctx context.Context) (siwc.Status, error) {
	var out siwc.Status
	err := c.post(ctx, SIWCStatusPath, nil, &out)
	return out, err
}

func (c *Client) SIWCPing(ctx context.Context) (PingResponse, error) {
	var out PingResponse
	err := c.post(ctx, SIWCPingPath, nil, &out)
	return out, err
}

func (c *Client) AccessToken(ctx context.Context) (AccessTokenResponse, error) {
	var out AccessTokenResponse
	err := c.post(ctx, AccessTokenPath, nil, &out)
	return out, err
}

func (c *Client) SIWCLogout(ctx context.Context) (LogoutResponse, error) {
	var out LogoutResponse
	err := c.post(ctx, SIWCLogoutPath, nil, &out)
	return out, err
}

func (c *Client) BeginLogin(ctx context.Context) (siwc.Registration, error) {
	var out siwc.Registration
	err := c.post(ctx, LoginBeginPath, nil, &out)
	return out, err
}

func (c *Client) SaveClientID(ctx context.Context, clientID string) error {
	return c.post(ctx, LoginClientPath, SaveClientIDRequest{ClientID: clientID}, nil)
}

func (c *Client) FinishLogin(ctx context.Context, login siwc.LoginResult) (siwc.Status, error) {
	var out siwc.Status
	err := c.post(ctx, LoginFinishPath, login, &out)
	return out, err
}

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	if in == nil {
		in = struct{}{}
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, requestTimeout)
		defer cancel()
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encode mem4j server request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build mem4j server request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("call mem4j server: %w", err)
	}
	defer resp.Body.Close()

	// The server can keep the request open after the body to finish saving
	// tokens, so read one JSON value instead of waiting for the end.
	dec := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes))
	switch resp.StatusCode {
	case http.StatusOK:
		if out == nil {
			return nil
		}
		if err := dec.Decode(out); err != nil {
			return fmt.Errorf("decode mem4j server response: %w", err)
		}
		return nil
	case http.StatusUnauthorized:
		return errAPIKeyRejected
	}
	var failure Failure
	if dec.Decode(&failure) != nil || failure.Error == "" {
		return fmt.Errorf("mem4j server returned HTTP %d", resp.StatusCode)
	}
	switch failure.SignIn {
	case recall.SignedOut:
		return siwc.ErrSignedOut
	case recall.PlanUsageDisabled:
		return siwc.ErrPlanUsageDisabled
	}
	return fmt.Errorf("mem4j server: %s", failure.Error)
}
