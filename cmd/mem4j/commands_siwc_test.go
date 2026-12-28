package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/siwc"
)

func TestWriteSIWCStatus(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	dir := t.TempDir()

	var buf bytes.Buffer
	missing := filepath.Join(dir, "missing.json")
	if err := writeSIWCStatus(missing, now, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "status: signed out") {
		t.Fatalf("missing file status = %q", buf.String())
	}

	writeCreds := func(name string, creds siwc.Credentials) string {
		t.Helper()
		p := filepath.Join(dir, name)
		raw, err := json.Marshal(creds)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// An expired access token stays valid as long as the refresh token is within 30 days.
	buf.Reset()
	validPath := writeCreds("valid.json", siwc.Credentials{
		ExtAgentHostID:       "urn:uuid:00000000-0000-4000-8000-000000000001",
		ClientID:             "oaiapp_1",
		Email:                "user@example.com",
		AccessToken:          "secret-at-never-print",
		RefreshToken:         "secret-rt-never-print",
		Scopes:               []string{"openid", siwc.PlanUsageScope},
		AccessTokenExpiresAt: now.Add(-time.Hour),
		RefreshTokenSavedAt:  now.Add(-24 * time.Hour),
	})
	if err := writeSIWCStatus(validPath, now, &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"status: signed in", "user@example.com", "valid, if unused", "auto-renews", "plan usage: enabled"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "expired") {
		t.Fatalf("status must not say expired while refresh token is valid:\n%s", out)
	}
	for _, leak := range []string{"secret-at-never-print", "secret-rt-never-print"} {
		if strings.Contains(out, leak) {
			t.Fatalf("status leaked %q:\n%s", leak, out)
		}
	}

	buf.Reset()
	expiredPath := writeCreds("expired.json", siwc.Credentials{
		ExtAgentHostID:       "urn:uuid:00000000-0000-4000-8000-000000000001",
		ClientID:             "oaiapp_1",
		Email:                "user@example.com",
		AccessToken:          "at",
		RefreshToken:         "rt",
		Scopes:               []string{"openid"},
		AccessTokenExpiresAt: now.Add(-31 * 24 * time.Hour),
		RefreshTokenSavedAt:  now.Add(-31 * 24 * time.Hour),
	})
	if err := writeSIWCStatus(expiredPath, now, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "expired, if unused") || !strings.Contains(buf.String(), "plan usage: disabled") {
		t.Fatalf("expired status = %q", buf.String())
	}
}

func TestSIWCStatusReadsTheGivenCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.json")
	if err := os.WriteFile(path, []byte(`{"email":"server@example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"siwc", "status", "-credentials", path}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "server@example.com") {
		t.Errorf("status = %q, want the account from the given file", out.String())
	}
}

func TestParseSIWCCommandValidation(t *testing.T) {
	for _, args := range [][]string{{"siwc"}, {"siwc", "unknown"}, {"siwc", "login", "extra"}} {
		if _, err := parseCommand(args, strings.NewReader("")); err == nil {
			t.Errorf("parseCommand(%v) = nil, want error", args)
		}
	}
}
