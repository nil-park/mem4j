package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/cloudlog"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/recalllog"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

const testKey = "test-key"

func testDeps(embeds *int) recall.Deps {
	return recall.Deps{
		Embed:        func(context.Context, string) ([]float64, error) { *embeds++; return []float64{1}, nil },
		ListEntities: func(context.Context) ([]graph.Entity, error) { return []graph.Entity{{Name: "repo-a"}}, nil },
		ListStatements: func(context.Context, string) ([]graph.Statement, error) {
			return []graph.Statement{{Key: "s1", Title: "배포 <규칙>"}}, nil
		},
		ListEvents: func(context.Context, string) ([]graph.Event, error) { return nil, nil },
		RecallReminders: func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) {
			return []graph.Reminder{{Key: "r1"}}, nil
		},
		RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) { return nil, nil },
		RecallEvents:     func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) { return nil, nil },
		Decide: func(_ context.Context, _ string, cands []recall.DecisionCandidate) (recall.DecisionResult, error) {
			scores := map[string]float64{}
			for _, c := range cands {
				scores[c.TypedKey] = 0.9
			}
			return recall.DecisionResult{Scores: scores}, nil
		},
	}
}

func newTestServer(t *testing.T, secrets *fakeSecretManager, embeds *int) *server {
	t.Helper()
	client := siwc.NewClientWithStore(newTestSecretStore(t, secrets))
	chatGPT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"response.output_text.delta","delta":"{\"entities\":[\"repo-a\"],\"queries\":[]}"}`+"\n\n")
		fmt.Fprint(w, `data: {"type":"response.completed","response":{"model":"m","usage":{"input_tokens":10,"output_tokens":2}}}`+"\n\n")
	}))
	t.Cleanup(chatGPT.Close)
	client.ResponsesURL = chatGPT.URL
	return &server{apiKey: testKey, recall: testDeps(embeds), siwc: client, memory: &memoryTools{}, recallCipher: testCipher(t), logger: cloudlog.New(io.Discard)}
}

func testCipher(t *testing.T) *recalllog.Cipher {
	t.Helper()
	c, err := recalllog.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func connect(t *testing.T, s *server, key string) *remote.Client {
	t.Helper()
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	keyPath := filepath.Join(t.TempDir(), "api-key.txt")
	if err := os.WriteFile(keyPath, []byte(key+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := remote.NewClient(srv.URL, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func validSignIn() siwc.Credentials {
	creds := signIn("r1")
	creds.AccessTokenExpiresAt = time.Now().Add(time.Hour)
	return creds
}

func TestRejectsRequestsWithoutTheAPIKey(t *testing.T) {
	embeds := 0
	s := newTestServer(t, &fakeSecretManager{}, &embeds)
	for _, apiKey := range []string{testKey, ""} {
		s.apiKey = apiKey
		for _, authorization := range []string{"", "Bearer", "Bearer ", "Bearer wrong", "Bearer test", "Basic test-key", "test-key"} {
			for _, path := range []string{remote.PromptRecallPath, remote.SessionContextPath, remote.LoginFinishPath, remote.AccessTokenPath, remote.InjectionsPath, "/unknown"} {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"Prompt":"p","Limit":5}`))
				req.Header.Set("Authorization", authorization)
				rec := httptest.NewRecorder()
				s.handler().ServeHTTP(rec, req)
				if rec.Code != http.StatusUnauthorized {
					t.Errorf("key %q, authorization %q, %s: status = %d, want 401", apiKey, authorization, path, rec.Code)
				}
			}
		}
	}
	if embeds != 0 {
		t.Errorf("embeds = %d, want no work before the key check", embeds)
	}
	if _, err := connect(t, newTestServer(t, &fakeSecretManager{}, &embeds), "wrong").SIWCStatus(t.Context()); !errors.Is(err, remote.ErrSetup) {
		t.Errorf("wrong key: err = %v, want ErrSetup", err)
	}
}

func TestSessionContextRequiresScopes(t *testing.T) {
	embeds := 0
	_, err := connect(t, newTestServer(t, &fakeSecretManager{}, &embeds), testKey).SessionContext(t.Context(), nil)
	if err == nil || !strings.Contains(err.Error(), "at least one scope is required") {
		t.Errorf("err = %v", err)
	}
}

func TestPromptRecallReturnsSelectedMemories(t *testing.T) {
	embeds := 0
	s := newTestServer(t, &fakeSecretManager{versions: []string{encodeSignIn(t, validSignIn())}}, &embeds)
	out, err := connect(t, s, testKey).PromptRecall(t.Context(), remote.RecallRequest{Input: recall.Input{Prompt: "배포", ActiveScopes: []string{"scope-a"}, Threshold: 0.75, Limit: 5}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Reminders) != 1 || len(out.Statements) != 1 || out.Statements[0].Title != "배포 <규칙>" ||
		out.SignIn != recall.SignedIn || out.QueryTokens == nil || out.QueryTokens.Input != 10 || len(out.Errors) != 0 {
		t.Errorf("out = %+v", out)
	}
}

func TestPromptRecallWithoutSignInStillReturnsReminders(t *testing.T) {
	embeds := 0
	s := newTestServer(t, &fakeSecretManager{}, &embeds)
	out, err := connect(t, s, testKey).PromptRecall(t.Context(), remote.RecallRequest{Input: recall.Input{Prompt: "배포", ActiveScopes: []string{"scope-a"}, Threshold: 0.75, Limit: 5}})
	if err != nil || out.SignIn != recall.SignedOut || len(out.Reminders) != 1 {
		t.Errorf("out = %+v, err = %v", out, err)
	}
}

func TestPromptRecallRespondsBeforeASlowTokenRenewalEnds(t *testing.T) {
	embeds := 0
	s := newTestServer(t, &fakeSecretManager{}, &embeds)
	release := make(chan struct{})
	store := &blockingStore{release: release, loaded: make(chan struct{})}
	s.siwc = siwc.NewClientWithStore(store)

	ctx, cancel := context.WithTimeout(t.Context(), responseMargin+300*time.Millisecond)
	defer cancel()
	out, err := connect(t, s, testKey).PromptRecall(ctx, remote.RecallRequest{Input: recall.Input{Prompt: "배포", ActiveScopes: []string{"scope-a"}, Threshold: 0.75, Limit: 5}})
	if err != nil || out.QueryError == "" || len(out.Reminders) != 1 {
		t.Errorf("out = %+v, err = %v; want the raw search result", out, err)
	}
	select {
	case <-store.loaded:
		t.Error("token renewal ended before the response")
	default:
	}
	close(release)
	<-store.loaded
}

// blockingStore ignores cancellation, like a token renewal in progress.
type blockingStore struct{ release, loaded chan struct{} }

func (b *blockingStore) Load(context.Context) (siwc.Credentials, bool, error) {
	<-b.release
	close(b.loaded)
	return siwc.Credentials{}, false, nil
}
func (b *blockingStore) Save(context.Context, siwc.Credentials) error    { return nil }
func (b *blockingStore) Replace(context.Context, siwc.Credentials) error { return nil }
func (b *blockingStore) Lock(context.Context) (func(), error)            { return func() {}, nil }

func TestRemoteSignInKeepsTokensOnTheServer(t *testing.T) {
	embeds := 0
	secrets := &fakeSecretManager{}
	client := connect(t, newTestServer(t, secrets, &embeds), testKey)
	ctx := t.Context()

	if err := client.SaveClientID(ctx, "client-1"); err == nil {
		t.Error("saved a client ID before the sign-in started")
	}
	registration, err := client.BeginLogin(ctx)
	if err != nil || registration.HostID == "" || registration.ClientID != "" {
		t.Fatalf("registration = %+v, err = %v", registration, err)
	}
	if err := client.SaveClientID(ctx, "client-1"); err != nil {
		t.Fatal(err)
	}
	login := siwc.LoginResult{ClientID: "client-1", Issuer: "i", Subject: "user-1", Email: "user@example.com", AccessToken: "a", RefreshToken: "r", Scope: "openid", ExpiresIn: 3600}
	if _, err := client.FinishLogin(ctx, login); !errors.Is(err, siwc.ErrPlanUsageDisabled) {
		t.Errorf("without plan usage: err = %v", err)
	}
	if registration, _ = client.BeginLogin(ctx); !registration.NeedsConsent || registration.ClientID != "client-1" {
		t.Errorf("registration after a declined permission = %+v", registration)
	}
	login.Scope = siwc.PlanUsageScope
	status, err := client.FinishLogin(ctx, login)
	if err != nil || !status.SignedIn || !status.PlanUsage || status.LoginExpiresAt.IsZero() {
		t.Fatalf("status = %+v, err = %v", status, err)
	}
	if check, err := client.CheckSignIn(ctx); err != nil || check.State != recall.SignedIn {
		t.Errorf("check = %+v, err = %v", check, err)
	}
	login.Subject = "user-2"
	if _, err := client.FinishLogin(ctx, login); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("another account: err = %v", err)
	}
}

func TestAccessTokenLeavesOutTheRefreshToken(t *testing.T) {
	embeds := 0
	creds := validSignIn()
	creds.AccessToken, creds.RefreshToken = "access-1", "refresh-1"
	var log bytes.Buffer
	s := newTestServer(t, &fakeSecretManager{versions: []string{encodeSignIn(t, creds)}}, &embeds)
	s.logger = cloudlog.New(&log)
	got, err := connect(t, s, testKey).AccessToken(t.Context())
	if err != nil || got.AccessToken != "access-1" || !got.ExpiresAt.Equal(creds.AccessTokenExpiresAt) {
		t.Errorf("token = %+v, err = %v", got, err)
	}

	req := httptest.NewRequest(http.MethodPost, remote.AccessTokenPath, strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+testKey)
	rec := httptest.NewRecorder()
	s.handler().ServeHTTP(rec, req)
	if rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(rec.Body.String(), "refresh-1") {
		t.Errorf("headers = %v, body = %s", rec.Header(), rec.Body.String())
	}
	if strings.Contains(log.String(), "access-1") {
		t.Errorf("log = %s", log.String())
	}

	signedOut := newTestServer(t, &fakeSecretManager{}, &embeds)
	if _, err := connect(t, signedOut, testKey).AccessToken(t.Context()); !errors.Is(err, siwc.ErrSignedOut) {
		t.Errorf("signed out: err = %v", err)
	}
}

func TestLoginFailsWhenTheSignInCannotBeSaved(t *testing.T) {
	embeds := 0
	secrets := &fakeSecretManager{versions: []string{encodeSignIn(t, func() siwc.Credentials {
		creds := validSignIn()
		creds.ExtAgentHostID, creds.Subject = "host", "user-1"
		return creds
	}())}}
	client := connect(t, newTestServer(t, secrets, &embeds), testKey)
	if _, err := client.SIWCStatus(t.Context()); err != nil {
		t.Fatal(err)
	}
	secrets.mu.Lock()
	secrets.failAdds = saveAttempts
	secrets.mu.Unlock()
	login := siwc.LoginResult{ClientID: "c", Subject: "user-1", Email: "new@example.com", AccessToken: "new", RefreshToken: "new", Scope: siwc.PlanUsageScope, ExpiresIn: 3600}
	if _, err := client.FinishLogin(t.Context(), login); err == nil {
		t.Error("sign-in succeeded without being saved")
	}
	if status, err := client.SIWCStatus(t.Context()); err != nil || status.Email != "" || !status.SignedIn {
		t.Errorf("status = %+v, err = %v; want the previous sign-in", status, err)
	}
}

func TestRequestErrors(t *testing.T) {
	embeds := 0
	var log bytes.Buffer
	s := newTestServer(t, &fakeSecretManager{}, &embeds)
	s.logger = cloudlog.New(&log)
	post := func(ctx context.Context, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testKey)
		rec := httptest.NewRecorder()
		s.handler().ServeHTTP(rec, req)
		return rec
	}
	for name, tc := range map[string]struct {
		path, body string
		want       int
	}{
		"empty body":   {remote.PromptRecallPath, "", http.StatusBadRequest},
		"blank prompt": {remote.PromptRecallPath, `{"Prompt":" ","Limit":5}`, http.StatusBadRequest},
		"no limit":     {remote.PromptRecallPath, `{"Prompt":"p"}`, http.StatusBadRequest},
		"no time":      {remote.PromptRecallPath, `{"Prompt":"p","Limit":5,"TimeoutMs":2000}`, http.StatusGatewayTimeout},
		"too large":    {remote.PromptRecallPath, `{"Prompt":"` + strings.Repeat("a", remote.MaxRequestBytes) + `"}`, http.StatusRequestEntityTooLarge},
		"no tokens":    {remote.LoginFinishPath, `{}`, http.StatusBadRequest},
		"signed out":   {remote.SIWCPingPath, `{}`, http.StatusBadGateway},
	} {
		if rec := post(t.Context(), tc.path, tc.body); rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", name, rec.Code, tc.want)
		}
	}
	if !strings.Contains(log.String(), `"severity":"WARNING"`) {
		t.Errorf("log = %s", log.String())
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if rec := post(canceled, remote.SIWCPingPath, `{}`); rec.Code != statusCanceled {
		t.Errorf("canceled: status = %d, want %d", rec.Code, statusCanceled)
	}
}

func TestReadAPIKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "api-key.txt")
	if _, err := readAPIKey(path); err == nil {
		t.Error("missing file: want an error")
	}
	for content, want := range map[string]string{"abc\r\n": "abc", " \n": ""} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readAPIKey(path)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("readAPIKey(%q) = %q, %v", content, got, err)
		}
	}
}
