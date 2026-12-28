package siwc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

type callbackResult struct {
	code           string
	issuedClientID string
	err            error
}

func (c *Client) Login(ctx context.Context, openURL func(authURL string) error) (Status, error) {
	existing, err := c.logins.BeginLogin(ctx)
	if err != nil {
		return Status{}, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Status{}, fmt.Errorf("listen for callback: %w", err)
	}
	defer ln.Close()

	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", ln.Addr().(*net.TCPAddr).Port, callbackPath)
	state, err := newRandomToken()
	if err != nil {
		return Status{}, err
	}
	nonce, err := newRandomToken()
	if err != nil {
		return Status{}, err
	}
	verifier, err := newRandomToken()
	if err != nil {
		return Status{}, err
	}

	authURL, err := buildAuthorizeURL(c.authorizeURL, authorizeParams{
		savedClientID: existing.ClientID,
		hostID:        existing.HostID,
		redirectURI:   redirectURI,
		resource:      c.resource,
		state:         state,
		nonce:         nonce,
		codeChallenge: pkceChallenge(verifier),
		needsConsent:  existing.NeedsConsent,
	})
	if err != nil {
		return Status{}, err
	}

	resCh := make(chan callbackResult, 1)
	var once sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc(callbackPath, func(w http.ResponseWriter, r *http.Request) {
		code, issuedClientID, cbErr := parseCallbackQuery(r.URL.Query(), state, existing.ClientID)
		if errors.Is(cbErr, errCallbackStateMismatch) {
			http.Error(w, "Invalid sign-in state.", http.StatusBadRequest)
			return
		}
		first := false
		once.Do(func() {
			first = true
			resCh <- callbackResult{code: code, issuedClientID: issuedClientID, err: cbErr}
		})
		if !first {
			http.Error(w, "Sign-in callback already handled.", http.StatusConflict)
			return
		}
		if cbErr != nil {
			http.Error(w, "Sign-in failed. You can close this tab and check the terminal.", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = fmt.Fprintln(w, "Sign-in response received. You can close this tab and return to the terminal.")
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if openURL != nil {
		if err := openURL(authURL); err != nil {
			return Status{}, err
		}
	}

	waitCtx, cancel := context.WithTimeout(ctx, c.loginTimeout)
	defer cancel()

	var cb callbackResult
	select {
	case cb = <-resCh:
	case <-waitCtx.Done():
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			return Status{}, errors.New("timed out waiting for ChatGPT sign-in callback")
		}
		return Status{}, waitCtx.Err()
	}
	if cb.err != nil {
		return Status{}, cb.err
	}

	// Persist the issued client ID before exchanging the code so a failed
	// exchange or ID token check does not register a duplicate client later.
	if existing.ClientID == "" {
		if err := c.logins.SaveClientID(ctx, cb.issuedClientID); err != nil {
			return Status{}, err
		}
	}

	exchangeCtx, exchangeCancel := context.WithTimeout(ctx, c.refreshTimeout)
	defer exchangeCancel()
	tok, err := c.postTokenForm(exchangeCtx, url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {cb.issuedClientID},
		"code":          {cb.code},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
		"resource":      {c.resource},
	})
	if err != nil {
		return Status{}, err
	}

	now := c.Now().UTC()
	claims, err := parseAndValidateIDToken(tok.IDToken, c.issuer, cb.issuedClientID, nonce, now)
	if err != nil {
		return Status{}, err
	}
	if existing.Subject != "" && claims.subject != existing.Subject {
		return Status{}, errors.New("signed-in account does not match the previously saved account")
	}

	return c.logins.FinishLogin(ctx, LoginResult{
		ClientID:     cb.issuedClientID,
		Issuer:       claims.issuer,
		Subject:      claims.subject,
		Email:        claims.email,
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		Scope:        tok.Scope,
		ExpiresIn:    tok.ExpiresIn,
	})
}
