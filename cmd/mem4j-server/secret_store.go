package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nil-park/mem4j/internal/siwc"
)

const (
	secretManagerURL     = "https://secretmanager.googleapis.com/v1/"
	siwcSecretID         = "mem4j-siwc"
	secretRequestTimeout = 5 * time.Second
	secretLockMaxWait    = 15 * time.Second
	saveAttempts         = 3
	saveRetryDelay       = 200 * time.Millisecond
	maxSecretBodyBytes   = 256 << 10
)

// secretStore keeps the ChatGPT sign-in in Secret Manager and in memory.
// It assumes a single server instance, so its lock covers only this process.
type secretStore struct {
	client     *http.Client
	secretURL  string
	versionURL string
	logger     *slog.Logger
	retryDelay time.Duration
	lock       chan struct{}

	mu      sync.Mutex
	creds   siwc.Credentials
	version string   // resource name of the version that creds came from
	stale   []string // replaced versions that are not destroyed yet
	unsaved bool
}

func newSecretStore(client *http.Client, projectID string, logger *slog.Logger) *secretStore {
	return &secretStore{
		client:     client,
		secretURL:  secretManagerURL + "projects/" + projectID + "/secrets/" + siwcSecretID,
		versionURL: secretManagerURL,
		logger:     logger,
		retryDelay: saveRetryDelay,
		lock:       make(chan struct{}, 1),
	}
}

func (s *secretStore) Lock(ctx context.Context) (func(), error) {
	waitCtx, cancel := context.WithTimeout(ctx, secretLockMaxWait)
	defer cancel()
	select {
	case s.lock <- struct{}{}:
		return func() { <-s.lock }, nil
	case <-waitCtx.Done():
		return nil, fmt.Errorf("wait for sign-in lock: %w", waitCtx.Err())
	}
}

// Load rereads the secret while signed out, so a newly uploaded sign-in is picked up.
func (s *secretStore) Load(ctx context.Context) (siwc.Credentials, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsaved {
		if err := s.persist(context.WithoutCancel(ctx), 1); err != nil {
			s.logger.Error("ChatGPT sign-in is still not saved", "error", err)
		}
	} else if !s.creds.HasTokens() {
		creds, version, err := s.access(ctx)
		if err != nil {
			return siwc.Credentials{}, false, err
		}
		s.creds, s.version = creds, version
	}
	return cloneCredentials(s.creds), s.version != "" || s.unsaved, nil
}

// Save succeeds once the credentials are in memory. The previous refresh token
// no longer works, so the server keeps using the new one and saves it again on
// the next Load if Secret Manager is unavailable.
func (s *secretStore) Save(ctx context.Context, creds siwc.Credentials) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.creds, s.unsaved = cloneCredentials(creds), true
	if err := s.persist(context.WithoutCancel(ctx), saveAttempts); err != nil {
		s.logger.Error("ChatGPT sign-in is not saved and will be lost if the instance stops", "error", err)
	}
	return nil
}

func (s *secretStore) persist(ctx context.Context, attempts int) error {
	data, err := json.Marshal(s.creds)
	if err != nil {
		return fmt.Errorf("encode sign-in: %w", err)
	}
	var added string
	for attempt := range attempts {
		if attempt > 0 {
			time.Sleep(s.retryDelay << (attempt - 1))
		}
		if added, err = s.addVersion(ctx, data); err == nil {
			break
		}
	}
	if err != nil {
		return err
	}
	if s.version != "" {
		s.stale = append(s.stale, s.version)
	}
	s.version, s.unsaved = added, false
	s.stale = slices.DeleteFunc(s.stale, func(version string) bool {
		if err := s.request(ctx, http.MethodPost, s.versionURL+version+":destroy", struct{}{}, nil); err != nil {
			s.logger.Warn("destroy replaced sign-in version failed", "error", err)
			return false
		}
		return true
	})
	return nil
}

type secretPayload struct {
	Data []byte `json:"data"`
}

func (s *secretStore) access(ctx context.Context) (siwc.Credentials, string, error) {
	var out struct {
		Name    string        `json:"name"`
		Payload secretPayload `json:"payload"`
	}
	err := s.request(ctx, http.MethodGet, s.secretURL+"/versions/latest:access", nil, &out)
	var statusErr *secretStatusError
	if errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound {
		return siwc.Credentials{}, "", nil
	}
	if err != nil {
		return siwc.Credentials{}, "", err
	}
	var creds siwc.Credentials
	if err := json.Unmarshal(out.Payload.Data, &creds); err != nil {
		return siwc.Credentials{}, "", errors.New("saved sign-in is not valid JSON")
	}
	return creds, out.Name, nil
}

func (s *secretStore) addVersion(ctx context.Context, data []byte) (string, error) {
	var out struct {
		Name string `json:"name"`
	}
	in := map[string]secretPayload{"payload": {Data: data}}
	if err := s.request(ctx, http.MethodPost, s.secretURL+":addVersion", in, &out); err != nil {
		return "", err
	}
	if out.Name == "" {
		return "", errors.New("Secret Manager returned no version name")
	}
	return out.Name, nil
}

type secretStatusError struct {
	status int
	code   string
}

func (e *secretStatusError) Error() string {
	return fmt.Sprintf("Secret Manager returned HTTP %d %s", e.status, e.code)
}

func (s *secretStore) request(ctx context.Context, method, url string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, secretRequestTimeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode Secret Manager request: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return fmt.Errorf("build Secret Manager request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("call Secret Manager: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSecretBodyBytes))
	if err != nil {
		return fmt.Errorf("read Secret Manager response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error struct {
				Status string `json:"status"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &failure) // The HTTP status alone is enough when the body is not JSON.
		return &secretStatusError{status: resp.StatusCode, code: strings.TrimSpace(failure.Error.Status)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("Secret Manager response is not valid JSON")
	}
	return nil
}

func cloneCredentials(creds siwc.Credentials) siwc.Credentials {
	creds.Scopes = slices.Clone(creds.Scopes)
	return creds
}
