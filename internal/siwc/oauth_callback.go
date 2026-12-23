package siwc

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
)

var errCallbackStateMismatch = errors.New("callback state mismatch")

type authorizeParams struct {
	savedClientID string
	hostID        string
	redirectURI   string
	resource      string
	state         string
	nonce         string
	codeChallenge string
	needsConsent  bool
}

func buildAuthorizeURL(endpoint string, p authorizeParams) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", errors.New("invalid authorize endpoint")
	}
	q := url.Values{}
	if p.savedClientID == "" {
		q.Set("client_id", dynamicClientID)
		q.Set("agent_name_hint", agentNameHint)
	} else {
		q.Set("client_id", p.savedClientID)
	}
	if p.needsConsent {
		q.Set("prompt", "consent")
	}
	q.Set("ext_agent_host_id", p.hostID)
	q.Set("response_type", "code")
	q.Set("redirect_uri", p.redirectURI)
	q.Set("scope", defaultScopes)
	q.Set("resource", p.resource)
	q.Set("state", p.state)
	q.Set("nonce", p.nonce)
	q.Set("code_challenge_method", "S256")
	q.Set("code_challenge", p.codeChallenge)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func parseCallbackQuery(query url.Values, expectedState, savedClientID string) (code, issuedClientID string, err error) {
	gotState := query.Get("state")
	if expectedState == "" || subtle.ConstantTimeCompare([]byte(gotState), []byte(expectedState)) != 1 {
		return "", "", errCallbackStateMismatch
	}
	if errCode := query.Get("error"); errCode != "" {
		code := sanitizeErrorCode(errCode)
		if code == "" {
			code = "unknown_error"
		}
		return "", "", fmt.Errorf("authorization failed: %s", code)
	}
	code = query.Get("code")
	if code == "" {
		return "", "", errors.New("callback missing authorization code")
	}
	cbClientID := query.Get("client_id")
	if savedClientID == "" {
		if cbClientID == "" || cbClientID == dynamicClientID {
			return "", "", errors.New("callback missing issued client_id")
		}
		return code, cbClientID, nil
	}
	if cbClientID != "" && cbClientID != savedClientID {
		return "", "", errors.New("callback client_id mismatch")
	}
	return code, savedClientID, nil
}

func newRandomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate random value: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
