package siwc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func makeTestJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return hdr + "." + payload + ".fake-sig"
}

func TestParseAndValidateIDToken(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	valid := func(aud any) string {
		return makeTestJWT(t, map[string]any{
			"iss":   defaultIssuer,
			"aud":   aud,
			"sub":   "user-sub-1",
			"email": "user@example.com",
			"nonce": "nonce-secret-xyz",
			"exp":   now.Add(time.Hour).Unix(),
		})
	}

	claims, err := parseAndValidateIDToken(valid("oaiapp_123"), defaultIssuer, "oaiapp_123", "nonce-secret-xyz", now)
	if err != nil {
		t.Fatalf("valid string aud rejected: %v", err)
	}
	if claims.issuer != defaultIssuer || claims.subject != "user-sub-1" || claims.email != "user@example.com" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	if _, err := parseAndValidateIDToken(valid([]string{"other", "oaiapp_123"}), defaultIssuer, "oaiapp_123", "nonce-secret-xyz", now); err != nil {
		t.Fatalf("valid array aud rejected: %v", err)
	}

	cases := []struct {
		name  string
		token string
		nonce string
	}{
		{"wrong issuer", makeTestJWT(t, map[string]any{"iss": "https://other.example", "aud": "oaiapp_123", "sub": "s", "nonce": "nonce-secret-xyz", "exp": now.Add(time.Hour).Unix()}), "nonce-secret-xyz"},
		{"wrong aud", valid("oaiapp_other"), "nonce-secret-xyz"},
		{"missing sub", makeTestJWT(t, map[string]any{"iss": defaultIssuer, "aud": "oaiapp_123", "nonce": "nonce-secret-xyz", "exp": now.Add(time.Hour).Unix()}), "nonce-secret-xyz"},
		{"expired", makeTestJWT(t, map[string]any{"iss": defaultIssuer, "aud": "oaiapp_123", "sub": "s", "nonce": "nonce-secret-xyz", "exp": now.Add(-time.Second).Unix()}), "nonce-secret-xyz"},
		{"exact exp", makeTestJWT(t, map[string]any{"iss": defaultIssuer, "aud": "oaiapp_123", "sub": "s", "nonce": "nonce-secret-xyz", "exp": now.Unix()}), "nonce-secret-xyz"},
		{"wrong nonce", valid("oaiapp_123"), "different-nonce"},
		{"malformed jwt", "not-a-jwt.secret-part", "nonce-secret-xyz"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseAndValidateIDToken(tc.token, defaultIssuer, "oaiapp_123", tc.nonce, now)
			if err == nil {
				t.Fatal("expected validation error")
			}
			for _, secret := range []string{tc.token, "nonce-secret-xyz", "secret-part"} {
				if secret != "" && strings.Contains(err.Error(), secret) {
					t.Fatalf("error leaked sensitive value %q: %v", secret, err)
				}
			}
		})
	}
}

func TestBuildAuthorizeURL(t *testing.T) {
	firstRaw, err := buildAuthorizeURL(defaultAuthorizeURL, authorizeParams{
		hostID:        "urn:uuid:00000000-0000-4000-8000-000000000001",
		redirectURI:   "http://127.0.0.1:12345/auth/callback",
		resource:      defaultResource,
		state:         "st-1",
		nonce:         "nc-1",
		codeChallenge: "cc-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	fq := mustParseQuery(t, firstRaw)
	if fq.Get("client_id") != dynamicClientID || fq.Get("agent_name_hint") != agentNameHint {
		t.Fatalf("first sign-in params = %v", fq)
	}
	if fq.Get("prompt") != "" || fq.Get("id_token_hint") != "" {
		t.Fatalf("unexpected prompt/id_token_hint on first sign-in: %v", fq)
	}
	if fq.Get("code_challenge_method") != "S256" || fq.Get("response_type") != "code" || fq.Get("scope") != defaultScopes || fq.Get("resource") != defaultResource {
		t.Fatalf("missing OAuth params on first sign-in: %v", fq)
	}

	returnRaw, err := buildAuthorizeURL(defaultAuthorizeURL, authorizeParams{
		savedClientID: "oaiapp_saved",
		hostID:        "urn:uuid:00000000-0000-4000-8000-000000000001",
		redirectURI:   "http://127.0.0.1:54321/auth/callback",
		resource:      defaultResource,
		state:         "st-2",
		nonce:         "nc-2",
		codeChallenge: "cc-2",
		needsConsent:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rq := mustParseQuery(t, returnRaw)
	if rq.Get("client_id") != "oaiapp_saved" {
		t.Fatalf("returning client_id = %q", rq.Get("client_id"))
	}
	if rq.Has("agent_name_hint") || rq.Has("id_token_hint") {
		t.Fatalf("returning sign-in must omit agent_name_hint and id_token_hint: %v", rq)
	}
	if rq.Get("prompt") != "consent" {
		t.Fatalf("expected prompt=consent when needsConsent is true, got %q", rq.Get("prompt"))
	}
}

func mustParseQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func TestParseCallbackQuery(t *testing.T) {
	code, clientID, err := parseCallbackQuery(url.Values{
		"code":      {"secret-code-1"},
		"state":     {"secret-state-1"},
		"client_id": {"oaiapp_new"},
	}, "secret-state-1", "")
	if err != nil || code != "secret-code-1" || clientID != "oaiapp_new" {
		t.Fatalf("first callback: code=%q client=%q err=%v", code, clientID, err)
	}

	_, clientID, err = parseCallbackQuery(url.Values{
		"code":  {"secret-code-2"},
		"state": {"secret-state-2"},
	}, "secret-state-2", "oaiapp_saved")
	if err != nil || clientID != "oaiapp_saved" {
		t.Fatalf("returning callback omitted client_id: client=%q err=%v", clientID, err)
	}

	_, clientID, err = parseCallbackQuery(url.Values{
		"code":      {"secret-code-3"},
		"state":     {"secret-state-3"},
		"client_id": {"oaiapp_saved"},
	}, "secret-state-3", "oaiapp_saved")
	if err != nil || clientID != "oaiapp_saved" {
		t.Fatalf("returning callback matching client_id: client=%q err=%v", clientID, err)
	}

	cases := []struct {
		name  string
		query url.Values
		saved string
		want  string
	}{
		{"state mismatch", url.Values{"code": {"c-leak"}, "state": {"wrong-state"}, "client_id": {"oaiapp_new"}}, "", "state mismatch"},
		{"access denied", url.Values{"error": {"access_denied"}, "error_description": {"leak-desc"}, "state": {"secret-state-1"}}, "", "access_denied"},
		{"first missing client_id", url.Values{"code": {"c-leak"}, "state": {"secret-state-1"}}, "", "issued client_id"},
		{"first dynamic client_id", url.Values{"code": {"c-leak"}, "state": {"secret-state-1"}, "client_id": {dynamicClientID}}, "", "issued client_id"},
		{"returning mismatched client_id", url.Values{"code": {"c-leak"}, "state": {"secret-state-1"}, "client_id": {"oaiapp_other"}}, "oaiapp_saved", "client_id mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := parseCallbackQuery(tc.query, "secret-state-1", tc.saved)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			for _, leak := range []string{"c-leak", "secret-state-1", "wrong-state", "leak-desc"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("error leaked %q: %v", leak, err)
				}
			}
		})
	}
}

func TestLoginIgnoresWrongStateAndPersistsIssuedClientIDOnFailure(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	var failExchange atomic.Bool
	var lastNonce atomic.Value

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failExchange.Load() {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		idToken := makeTestJWT(t, map[string]any{
			"iss":   defaultIssuer,
			"aud":   form.Get("client_id"),
			"sub":   "sub-user-1",
			"email": "user@example.com",
			"nonce": lastNonce.Load().(string),
			"exp":   now.Add(time.Hour).Unix(),
		})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"at-1","refresh_token":"rt-1","id_token":%q,"expires_in":3600,"scope":%q}`, idToken, defaultScopes)
	}))
	defer srv.Close()

	// Wrong and missing state return 400 and login keeps waiting for the real callback.
	credsPath := filepath.Join(t.TempDir(), "siwc.json")
	c := NewClient(credsPath)
	c.tokenURL = srv.URL
	c.Now = func() time.Time { return now }

	badStatuses := make(chan int, 2)
	_, err := c.Login(context.Background(), func(authURL string) error {
		q := mustParseQuery(t, authURL)
		lastNonce.Store(q.Get("nonce"))
		base, _ := url.Parse(q.Get("redirect_uri"))
		go func() {
			for _, badQ := range []url.Values{{"code": {"c"}}, {"code": {"c"}, "state": {"wrong"}}} {
				u := *base
				u.RawQuery = badQ.Encode()
				resp, getErr := http.Get(u.String())
				if getErr == nil {
					badStatuses <- resp.StatusCode
					_ = resp.Body.Close()
				}
			}
			valid := *base
			valid.RawQuery = url.Values{"code": {"good-code"}, "state": {q.Get("state")}, "client_id": {"oaiapp_first"}}.Encode()
			resp, getErr := http.Get(valid.String())
			if getErr == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	})
	if err != nil {
		t.Fatalf("login failed after stray callbacks: %v", err)
	}
	for range 2 {
		if status := <-badStatuses; status != http.StatusBadRequest {
			t.Fatalf("stray callback status = %d, want 400", status)
		}
	}

	// Returning login with failing exchange leaves existing working credentials untouched.
	before, err := os.ReadFile(credsPath)
	if err != nil {
		t.Fatal(err)
	}
	failExchange.Store(true)
	_, err = c.Login(context.Background(), func(authURL string) error {
		q := mustParseQuery(t, authURL)
		base, _ := url.Parse(q.Get("redirect_uri"))
		base.RawQuery = url.Values{"code": {"good-code"}, "state": {q.Get("state")}}.Encode()
		go func() {
			if resp, getErr := http.Get(base.String()); getErr == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	})
	if err == nil {
		t.Fatal("expected exchange error on returning login")
	}
	after, err := os.ReadFile(credsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("failed returning login modified existing working credentials")
	}

	// First login with failing exchange still persists the issued client ID and no tokens.
	freshPath := filepath.Join(t.TempDir(), "siwc.json")
	freshClient := NewClient(freshPath)
	freshClient.tokenURL = srv.URL
	freshClient.Now = func() time.Time { return now }
	_, err = freshClient.Login(context.Background(), func(authURL string) error {
		q := mustParseQuery(t, authURL)
		base, _ := url.Parse(q.Get("redirect_uri"))
		base.RawQuery = url.Values{"code": {"good-code"}, "state": {q.Get("state")}, "client_id": {"oaiapp_persisted"}}.Encode()
		go func() {
			if resp, getErr := http.Get(base.String()); getErr == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	})
	if err == nil {
		t.Fatal("expected exchange error on first login")
	}
	saved, ok, loadErr := LoadCredentials(freshPath)
	if loadErr != nil || !ok || saved.ClientID != "oaiapp_persisted" || saved.HasTokens() || saved.ExtAgentHostID == "" {
		t.Fatalf("expected issued client_id saved without tokens: %+v ok=%v err=%v", saved, ok, loadErr)
	}
}

func TestConcurrentRefreshSingleRequest(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		if form.Get("grant_type") != "refresh_token" || form.Get("client_id") != "oaiapp_1" || form.Get("resource") != defaultResource || form.Has("scope") {
			t.Errorf("unexpected refresh form: %v", form)
		}
		time.Sleep(150 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"new-at-%d","refresh_token":"new-rt-%d","expires_in":3600,"scope":"%s"}`, n, n, defaultScopes)
	}))
	defer srv.Close()

	credsPath := filepath.Join(t.TempDir(), "siwc.json")
	if err := saveCredentials(credsPath, Credentials{
		ExtAgentHostID:       "urn:uuid:00000000-0000-4000-8000-000000000001",
		ClientID:             "oaiapp_1",
		Issuer:               srv.URL,
		Subject:              "sub-1",
		Email:                "user@example.com",
		AccessToken:          "old-at",
		RefreshToken:         "old-rt",
		Scopes:               parseScopes(defaultScopes),
		AccessTokenExpiresAt: now.Add(2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	c := NewClient(credsPath)
	c.tokenURL = srv.URL
	c.Now = func() time.Time { return now }

	var wg sync.WaitGroup
	results := make([]AccessTokenResult, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = c.EnsureAccessToken(context.Background())
		}(i)
	}
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("refresh calls = %d, want 1", calls.Load())
	}
	refreshedCount := 0
	for i := range 2 {
		if errs[i] != nil {
			t.Fatalf("caller %d failed: %v", i, errs[i])
		}
		if results[i].AccessToken != "new-at-1" {
			t.Fatalf("caller %d token = %q, want new-at-1", i, results[i].AccessToken)
		}
		if want := now.Add(time.Hour); !results[i].ExpiresAt.Equal(want) {
			t.Errorf("caller %d expires at %v, want %v", i, results[i].ExpiresAt, want)
		}
		if results[i].Refreshed {
			refreshedCount++
		}
	}
	if refreshedCount != 1 {
		t.Fatalf("refreshedCount = %d, want 1", refreshedCount)
	}
	saved, ok, err := LoadCredentials(credsPath)
	if err != nil || !ok || saved.RefreshToken != "new-rt-1" || saved.RefreshTokenSavedAt.IsZero() {
		t.Fatalf("saved creds = %+v, ok=%v err=%v", saved, ok, err)
	}
}

func TestRefreshNotCancelledByCallerContext(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"rotated-at","refresh_token":"rotated-rt","expires_in":3600,"scope":"%s"}`, defaultScopes)
	}))
	defer srv.Close()

	credsPath := filepath.Join(t.TempDir(), "siwc.json")
	if err := saveCredentials(credsPath, Credentials{
		ExtAgentHostID:       "urn:uuid:00000000-0000-4000-8000-000000000001",
		ClientID:             "oaiapp_1",
		AccessToken:          "old-at",
		RefreshToken:         "old-rt",
		Scopes:               parseScopes(defaultScopes),
		AccessTokenExpiresAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	c := NewClient(credsPath)
	c.tokenURL = srv.URL
	c.Now = func() time.Time { return now }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.EnsureAccessToken(ctx)
		done <- err
	}()
	<-started
	cancel()
	time.Sleep(50 * time.Millisecond)
	close(release)

	err := <-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled after saving", err)
	}
	saved, ok, loadErr := LoadCredentials(credsPath)
	if loadErr != nil || !ok || saved.AccessToken != "rotated-at" || saved.RefreshToken != "rotated-rt" {
		t.Fatalf("rotated token was not saved: %+v ok=%v err=%v", saved, ok, loadErr)
	}
}

func TestRefreshErrorClassification(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	unusableCodes := []string{
		"invalid_grant",
		"invalid_refresh_token",
		"token_expired",
		"refresh_token_expired",
		"refresh_token_invalidated",
		"refresh_token_reused",
	}
	for _, code := range unusableCodes {
		t.Run("signed_out_"+code, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprintf(w, `{"error":%q,"error_description":"secret-detail-must-not-leak"}`, code)
			}))
			defer srv.Close()

			credsPath := filepath.Join(t.TempDir(), "siwc.json")
			if err := saveCredentials(credsPath, Credentials{
				ExtAgentHostID:       "urn:uuid:00000000-0000-4000-8000-000000000001",
				ClientID:             "oaiapp_keep",
				Subject:              "sub-keep",
				Email:                "user@example.com",
				AccessToken:          "secret-at",
				RefreshToken:         "secret-rt",
				Scopes:               parseScopes(defaultScopes),
				AccessTokenExpiresAt: now.Add(time.Minute),
			}); err != nil {
				t.Fatal(err)
			}
			c := NewClient(credsPath)
			c.tokenURL = srv.URL
			c.Now = func() time.Time { return now }

			_, err := c.EnsureAccessToken(context.Background())
			if !errors.Is(err, ErrSignedOut) {
				t.Fatalf("err = %v, want ErrSignedOut", err)
			}
			for _, leak := range []string{"secret-detail-must-not-leak", "secret-at", "secret-rt"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("error leaked %q: %v", leak, err)
				}
			}
			saved, ok, loadErr := LoadCredentials(credsPath)
			if loadErr != nil || !ok {
				t.Fatalf("load saved: ok=%v err=%v", ok, loadErr)
			}
			if saved.HasTokens() || saved.ClientID != "oaiapp_keep" || saved.ExtAgentHostID != "urn:uuid:00000000-0000-4000-8000-000000000001" || saved.Subject != "sub-keep" {
				t.Fatalf("unexpected cleared credentials: %+v", saved)
			}
		})
	}

	tempCases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"http_500", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":"server_error","message":"secret-detail"}}`))
		}},
		{"invalid_client", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_client","error_description":"secret-detail"}`))
		}},
		{"timeout", func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(150 * time.Millisecond)
		}},
	}
	for _, tc := range tempCases {
		t.Run("preserve_"+tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()

			credsPath := filepath.Join(t.TempDir(), "siwc.json")
			if err := saveCredentials(credsPath, Credentials{
				ExtAgentHostID:       "urn:uuid:00000000-0000-4000-8000-000000000001",
				ClientID:             "oaiapp_keep",
				AccessToken:          "keep-at",
				RefreshToken:         "keep-rt",
				Scopes:               parseScopes(defaultScopes),
				AccessTokenExpiresAt: now.Add(time.Minute),
			}); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(credsPath)
			if err != nil {
				t.Fatal(err)
			}
			c := NewClient(credsPath)
			c.tokenURL = srv.URL
			c.Now = func() time.Time { return now }
			c.refreshTimeout = 50 * time.Millisecond

			_, err = c.EnsureAccessToken(context.Background())
			if err == nil || errors.Is(err, ErrSignedOut) {
				t.Fatalf("err = %v, want non-signed-out error", err)
			}
			if strings.Contains(err.Error(), "secret-detail") || strings.Contains(err.Error(), "keep-rt") {
				t.Fatalf("error leaked secret: %v", err)
			}
			after, err := os.ReadFile(credsPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatalf("credential file modified on temporary error:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

func TestLoginMissingScopeAndPreservesWorkingCreds(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	var lastNonce atomic.Value
	var lastAuthQuery atomic.Value
	grantPlanScope := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		scope := "openid profile email offline_access resource.invoke"
		if grantPlanScope {
			scope = defaultScopes
		}
		idToken := makeTestJWT(t, map[string]any{
			"iss":   defaultIssuer,
			"aud":   form.Get("client_id"),
			"sub":   "sub-user-1",
			"email": "user@example.com",
			"nonce": lastNonce.Load().(string),
			"exp":   now.Add(time.Hour).Unix(),
		})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"at-1","refresh_token":"rt-1","id_token":%q,"expires_in":3600,"scope":%q}`, idToken, scope)
	}))
	defer srv.Close()

	runLogin := func(c *Client, cbClientID string) error {
		_, err := c.Login(context.Background(), func(authURL string) error {
			u, parseErr := url.Parse(authURL)
			if parseErr != nil {
				return parseErr
			}
			q := u.Query()
			lastAuthQuery.Store(q)
			lastNonce.Store(q.Get("nonce"))
			cbURL, _ := url.Parse(q.Get("redirect_uri"))
			cbQ := url.Values{"code": {"code-secret"}, "state": {q.Get("state")}}
			if cbClientID != "" {
				cbQ.Set("client_id", cbClientID)
			}
			cbURL.RawQuery = cbQ.Encode()
			go func() {
				resp, getErr := http.Get(cbURL.String())
				if getErr == nil {
					_ = resp.Body.Close()
				}
			}()
			return nil
		})
		return err
	}

	credsPath := filepath.Join(t.TempDir(), "siwc.json")
	c := NewClient(credsPath)
	c.tokenURL = srv.URL
	c.Now = func() time.Time { return now }

	if err := runLogin(c, "oaiapp_issued"); !errors.Is(err, ErrPlanUsageDisabled) {
		t.Fatalf("first login err = %v, want ErrPlanUsageDisabled", err)
	}
	saved, ok, err := LoadCredentials(credsPath)
	if err != nil || !ok || saved.HasTokens() || saved.ClientID != "oaiapp_issued" || !saved.NeedsConsent || saved.ExtAgentHostID == "" {
		t.Fatalf("unexpected creds after declined scope: %+v ok=%v err=%v", saved, ok, err)
	}

	grantPlanScope = true
	if err := runLogin(c, ""); err != nil {
		t.Fatalf("second login failed: %v", err)
	}
	secondQ := lastAuthQuery.Load().(url.Values)
	if secondQ.Get("client_id") != "oaiapp_issued" || secondQ.Has("agent_name_hint") || secondQ.Get("prompt") != "consent" {
		t.Fatalf("second authorize query = %v", secondQ)
	}
	rawJSON, err := os.ReadFile(credsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), "id_token") {
		t.Fatalf("credential file must not persist id_token: %s", rawJSON)
	}

	grantPlanScope = false
	if err := runLogin(c, "oaiapp_issued"); !errors.Is(err, ErrPlanUsageDisabled) {
		t.Fatalf("third login err = %v, want ErrPlanUsageDisabled", err)
	}
	after, err := os.ReadFile(credsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rawJSON, after) {
		t.Fatal("failed returning login modified existing working credentials")
	}
}

func TestLogoutDiscoveryRetryAndFallback(t *testing.T) {
	var revokeCalls atomic.Int32
	failAlways := false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"revocation_endpoint":"%s/revoke"}`, srv.URL)
		case "/revoke":
			n := revokeCalls.Add(1)
			if failAlways || n == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	seed := func(t *testing.T) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "siwc.json")
		if err := saveCredentials(p, Credentials{
			ExtAgentHostID:       "urn:uuid:00000000-0000-4000-8000-000000000001",
			ClientID:             "oaiapp_1",
			Subject:              "sub-1",
			Email:                "user@example.com",
			AccessToken:          "at-1",
			RefreshToken:         "rt-1",
			Scopes:               parseScopes(defaultScopes),
			AccessTokenExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		return p
	}

	p1 := seed(t)
	c1 := NewClient(p1)
	c1.issuer = srv.URL
	res1, err := c1.Logout(context.Background())
	if err != nil || !res1.RevocationConfirmed || revokeCalls.Load() != 2 {
		t.Fatalf("logout retry: res=%+v calls=%d err=%v", res1, revokeCalls.Load(), err)
	}
	saved1, _, _ := LoadCredentials(p1)
	if saved1.HasTokens() || saved1.ClientID != "oaiapp_1" || saved1.ExtAgentHostID == "" {
		t.Fatalf("saved1 = %+v", saved1)
	}

	failAlways = true
	p2 := seed(t)
	c2 := NewClient(p2)
	c2.issuer = srv.URL
	res2, err := c2.Logout(context.Background())
	if err != nil || res2.RevocationConfirmed || res2.RevocationErr == nil {
		t.Fatalf("logout unconfirmed: res=%+v err=%v", res2, err)
	}
	saved2, _, _ := LoadCredentials(p2)
	if saved2.HasTokens() || saved2.ClientID != "oaiapp_1" {
		t.Fatalf("tokens must still be cleared on unconfirmed revocation: %+v", saved2)
	}
}

func TestParseResponsesSSE(t *testing.T) {
	completed := strings.Join([]string{
		": keepalive",
		"event: response.output_text.delta",
		`data: {"type":"response.output_text.delta","delta":"{\"entities\":"}`,
		"",
		"event: response.output_text.delta",
		`data: {"type":"response.output_text.delta","delta":"[\"alpha\"],\"queries\":[\"q1\"]}"}`,
		"",
		"event: response.completed",
		`data: {"type":"response.completed","response":{"model":"gpt-6.2-sol","usage":{"input_tokens":500,"input_tokens_details":{"cached_tokens":200},"output_tokens":25}}}`,
		"",
		"",
	}, "\r\n")
	res, err := parseResponsesSSE(strings.NewReader(completed), "req-1")
	if err != nil {
		t.Fatalf("completed stream failed: %v", err)
	}
	if res.Text != `{"entities":["alpha"],"queries":["q1"]}` || res.Model != "gpt-6.2-sol" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Usage.InputTokens != 500 || res.Usage.CachedTokens != 200 || res.Usage.OutputTokens != 25 {
		t.Fatalf("unexpected usage: %+v", res.Usage)
	}

	cases := []struct {
		name   string
		stream string
		want   string
	}{
		{"failed", "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"subscription_sharing_usage_limit_exceeded\"}}}\n\n", "subscription_sharing_usage_limit_exceeded"},
		{"incomplete", "data: {\"type\":\"response.incomplete\",\"response\":{\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n\n", "max_output_tokens"},
		{"error event", "data: {\"type\":\"error\",\"error\":{\"code\":\"server_error\",\"param\":\"input\"}}\n\n", "server_error"},
		{"truncated", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n", "missing_response_completed"},
		{"done without completed", "data: [DONE]\n\n", "missing_response_completed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseResponsesSSE(strings.NewReader(tc.stream), "req-9")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestStreamResponsesHTTPErrorRedactsBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-request-id", "req_abc")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"secret-token-echo"}}`))
	}))
	defer srv.Close()

	c := NewClient(filepath.Join(t.TempDir(), "missing.json"))
	c.ResponsesURL = srv.URL
	_, err := c.StreamResponses(context.Background(), "secret-token-echo", ResponsesRequest{
		Model: pingModel,
		Input: []InputItem{InputMessage{Role: "user", Content: "hi"}},
	})
	if err == nil || !strings.Contains(err.Error(), "subscription_sharing_usage_limit_exceeded") || !strings.Contains(err.Error(), "req_abc") {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(err.Error(), "secret-token-echo") {
		t.Fatalf("error leaked secret: %v", err)
	}
}
