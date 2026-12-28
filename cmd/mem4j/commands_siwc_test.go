package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/siwc"
)

func TestWriteSIWCStatus(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	for name, tc := range map[string]struct {
		status  siwc.Status
		want    []string
		without string
	}{
		"signed out": {
			siwc.Status{Email: "user@example.com", NeedsConsent: true},
			[]string{"status: signed out", "user@example.com", "needs consent: true"}, "login expires",
		},
		// An expired access token is renewed, so only the login expiry matters.
		"signed in": {
			siwc.Status{SignedIn: true, Email: "user@example.com", PlanUsage: true, LoginExpiresAt: now.Add(time.Hour), AccessTokenExpiresAt: now.Add(-time.Hour)},
			[]string{"status: signed in", "user@example.com", "valid, if unused", "auto-renews", "plan usage: enabled"}, "(expired",
		},
		"expired": {
			siwc.Status{SignedIn: true, LoginExpiresAt: now.Add(-time.Hour)},
			[]string{"expired, if unused", "plan usage: disabled"}, "(valid",
		},
	} {
		var out bytes.Buffer
		writeSIWCStatus(tc.status, now, &out)
		for _, want := range tc.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: missing %q in:\n%s", name, want, out.String())
			}
		}
		if strings.Contains(out.String(), tc.without) {
			t.Errorf("%s: unexpected %q in:\n%s", name, tc.without, out.String())
		}
	}
}

func TestParseSIWCCommandValidation(t *testing.T) {
	for _, args := range [][]string{{"siwc"}, {"siwc", "unknown"}, {"siwc", "login", "extra"}} {
		if _, err := parseCommand(args, strings.NewReader("")); err == nil {
			t.Errorf("parseCommand(%v) = nil, want error", args)
		}
	}
}
