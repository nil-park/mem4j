package siwc

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
)

type idTokenClaims struct {
	issuer  string
	subject string
	email   string
}

// parseAndValidateIDToken verifies issuer, audience, expiry, subject, and nonce
// without verifying the JWS signature: mem4j receives the token directly over
// HTTPS from OpenAI's token endpoint and does not use account claims for
// authorization decisions.
func parseAndValidateIDToken(rawJWT, expectedIssuer, expectedClientID, expectedNonce string, now time.Time) (idTokenClaims, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return idTokenClaims{}, errors.New("invalid ID token format")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return idTokenClaims{}, errors.New("decode ID token payload failed")
	}
	var raw struct {
		Iss   string          `json:"iss"`
		Aud   json.RawMessage `json:"aud"`
		Sub   string          `json:"sub"`
		Email string          `json:"email"`
		Nonce string          `json:"nonce"`
		Exp   *float64        `json:"exp"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return idTokenClaims{}, errors.New("parse ID token payload failed")
	}
	aud, err := parseAudience(raw.Aud)
	if err != nil {
		return idTokenClaims{}, err
	}
	if raw.Iss != expectedIssuer {
		return idTokenClaims{}, errors.New("ID token issuer mismatch")
	}
	if expectedClientID == "" || !slices.Contains(aud, expectedClientID) {
		return idTokenClaims{}, errors.New("ID token audience mismatch")
	}
	if raw.Sub == "" {
		return idTokenClaims{}, errors.New("ID token missing subject")
	}
	if raw.Exp == nil || math.IsNaN(*raw.Exp) || math.IsInf(*raw.Exp, 0) || *raw.Exp <= 0 {
		return idTokenClaims{}, errors.New("ID token missing expiry")
	}
	exp := time.Unix(int64(*raw.Exp), 0).UTC()
	if !exp.After(now) {
		return idTokenClaims{}, errors.New("ID token expired")
	}
	if expectedNonce == "" || subtle.ConstantTimeCompare([]byte(raw.Nonce), []byte(expectedNonce)) != 1 {
		return idTokenClaims{}, errors.New("ID token nonce mismatch")
	}
	return idTokenClaims{
		issuer:  raw.Iss,
		subject: raw.Sub,
		email:   raw.Email,
	}, nil
}

func parseAudience(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("ID token missing audience")
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		if single == "" {
			return nil, errors.New("ID token missing audience")
		}
		return []string{single}, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil && len(list) > 0 {
		return list, nil
	}
	return nil, errors.New("invalid ID token audience")
}
