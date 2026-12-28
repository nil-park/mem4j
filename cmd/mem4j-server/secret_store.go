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
	resaveInterval       = 30 * time.Second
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

	mu       sync.Mutex
	creds    siwc.Credentials
	version  string   // resource name of the version that creds came from
	stale    []string // replaced versions that are not destroyed yet
	loaded   bool
	unsaved  bool
	nextSave time.Time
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

func (s *secretStore) Load(ctx context.Context) (siwc.Credentials, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsaved && !time.Now().Before(s.nextSave) {
		if err := s.persist(ctx, s.creds, 1); err != nil {
			s.logUnsaved(err)
		}
	}
	if !s.loaded {
		creds, version, err := s.access(ctx)
		if err != nil {
			return siwc.Credentials{}, false, err
		}
		s.creds, s.version, s.loaded = creds, version, true
	}
	return cloneCredentials(s.creds), s.version != "" || s.unsaved, nil
}

// Save leaves the current credentials in place when it fails.
func (s *secretStore) Save(ctx context.Context, creds siwc.Credentials) error {
	defer s.destroyStale(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persist(ctx, creds, saveAttempts)
}

// Replace keeps new tokens in memory when they cannot be written, and writes
// them later. It reports a failure only when the user is signed out, because
// then nothing in memory can stand in for the saved state.
func (s *secretStore) Replace(ctx context.Context, creds siwc.Credentials) error {
	defer s.destroyStale(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.persist(ctx, creds, saveAttempts)
	if err == nil {
		return nil
	}
	s.creds, s.loaded, s.unsaved = cloneCredentials(creds), true, true
	s.logUnsaved(err)
	if creds.HasTokens() {
		return nil
	}
	return err
}

// logUnsaved requires s.mu.
func (s *secretStore) logUnsaved(err error) {
	s.nextSave = time.Now().Add(resaveInterval)
	s.logger.Error("ChatGPT sign-in state is only in memory and will be lost if the instance stops", "signedIn", s.creds.HasTokens(), "error", err)
}

// persist requires s.mu.
func (s *secretStore) persist(ctx context.Context, creds siwc.Credentials, attempts int) error {
	added, err := s.addVersion(context.WithoutCancel(ctx), creds, attempts)
	if err != nil {
		return err
	}
	if s.version != "" {
		s.stale = append(s.stale, s.version)
	}
	s.creds, s.version = cloneCredentials(creds), added
	s.loaded, s.unsaved = true, false
	return nil
}

func (s *secretStore) destroyStale(ctx context.Context) {
	s.mu.Lock()
	versions := s.stale
	s.stale = nil
	s.mu.Unlock()

	var remaining []string
	for _, version := range versions {
		err := s.request(context.WithoutCancel(ctx), http.MethodPost, s.versionURL+version+":destroy", struct{}{}, nil)
		if err != nil && !isVersionGone(err) {
			s.logger.Warn("destroy replaced sign-in version failed", "error", err)
			remaining = append(remaining, version)
		}
	}
	if len(remaining) > 0 {
		s.mu.Lock()
		s.stale = append(s.stale, remaining...)
		s.mu.Unlock()
	}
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
	if isVersionGone(err) {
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

func (s *secretStore) addVersion(ctx context.Context, creds siwc.Credentials, attempts int) (string, error) {
	data, err := json.Marshal(creds)
	if err != nil {
		return "", fmt.Errorf("encode sign-in: %w", err)
	}
	in := map[string]secretPayload{"payload": {Data: data}}
	var out struct {
		Name string `json:"name"`
	}
	for attempt := range attempts {
		if attempt > 0 {
			time.Sleep(s.retryDelay << (attempt - 1))
		}
		if err = s.request(ctx, http.MethodPost, s.secretURL+":addVersion", in, &out); err == nil {
			break
		}
	}
	if err != nil {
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

// isVersionGone reports a version that is missing, disabled, or destroyed.
func isVersionGone(err error) bool {
	var statusErr *secretStatusError
	return errors.As(err, &statusErr) &&
		(statusErr.status == http.StatusNotFound || statusErr.code == "FAILED_PRECONDITION")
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
