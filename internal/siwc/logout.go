package siwc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/localfile"
)

type LogoutResult struct {
	AlreadySignedOut    bool
	RevocationConfirmed bool
	RevocationSkipped   bool
	RevocationErr       error
}

func (c *Client) Logout(ctx context.Context) (LogoutResult, error) {
	var res LogoutResult
	err := localfile.WithLockContext(ctx, c.credsPath, c.lockMaxWait, c.lockStaleAge, func() error {
		creds, exists, err := LoadCredentials(c.credsPath)
		if err != nil {
			return err
		}
		if !exists || !creds.HasTokens() {
			res.AlreadySignedOut = true
			return nil
		}

		if creds.RefreshToken != "" && creds.ClientID != "" {
			revCtx, cancel := context.WithTimeout(ctx, c.revokeTimeout)
			err := c.revokeRefreshToken(revCtx, creds.ClientID, creds.RefreshToken)
			cancel()
			if err != nil {
				res.RevocationErr = err
			} else {
				res.RevocationConfirmed = true
			}
		} else {
			res.RevocationSkipped = true
		}

		creds.clearTokens()
		if err := saveCredentials(c.credsPath, creds); err != nil {
			return fmt.Errorf("clear siwc tokens: %w", err)
		}
		return nil
	})
	return res, err
}

func (c *Client) revokeRefreshToken(ctx context.Context, clientID, refreshToken string) error {
	endpoint, err := c.discoverRevocationEndpoint(ctx)
	if err != nil {
		return err
	}
	form := url.Values{
		"token":           {refreshToken},
		"token_type_hint": {"refresh_token"},
		"client_id":       {clientID},
	}.Encode()

	backoffs := []time.Duration{200 * time.Millisecond, 500 * time.Millisecond}
	var lastErr error
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		if attempt > 0 {
			wait := backoffs[attempt-1] + time.Duration(rand.IntN(100))*time.Millisecond
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		retry, err := c.doRevokeRequest(reqCtx, endpoint, form)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		if !retry {
			return err
		}
	}
	return lastErr
}

func (c *Client) discoverRevocationEndpoint(ctx context.Context) (string, error) {
	issuerURL, err := url.Parse(c.issuer)
	if err != nil || issuerURL.Scheme == "" || issuerURL.Host == "" {
		return "", errors.New("invalid issuer URL")
	}
	discURL := strings.TrimRight(c.issuer, "/") + "/.well-known/openid-configuration"
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, discURL, nil)
	if err != nil {
		return "", errors.New("build discovery request failed")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch openid configuration: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscoveryBodyBytes))
	if err != nil {
		return "", errors.New("read openid configuration failed")
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("openid configuration returned HTTP %d", resp.StatusCode)
	}
	var doc struct {
		RevocationEndpoint string `json:"revocation_endpoint"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", errors.New("parse openid configuration failed")
	}
	revURL, err := url.Parse(doc.RevocationEndpoint)
	if err != nil || revURL.Host == "" || revURL.Scheme != issuerURL.Scheme {
		return "", errors.New("invalid revocation endpoint in openid configuration")
	}
	if issuerURL.Scheme == "https" && revURL.Scheme != "https" {
		return "", errors.New("revocation endpoint must use HTTPS")
	}
	return doc.RevocationEndpoint, nil
}

func (c *Client) doRevokeRequest(ctx context.Context, endpoint, encodedForm string) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(encodedForm))
	if err != nil {
		return false, errors.New("build revocation request failed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return true, fmt.Errorf("revocation request failed: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
	if resp.StatusCode == http.StatusOK {
		return false, nil
	}
	if resp.StatusCode >= 500 && resp.StatusCode <= 599 {
		return true, fmt.Errorf("revocation endpoint returned HTTP %d", resp.StatusCode)
	}
	return false, fmt.Errorf("revocation endpoint returned HTTP %d", resp.StatusCode)
}
