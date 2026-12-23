package claudecli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/siwc"
)

func seedSIWCTestCreds(t *testing.T, dir string, now time.Time) string {
	t.Helper()
	path := filepath.Join(dir, "siwc.json")
	raw, err := json.Marshal(siwc.Credentials{
		ExtAgentHostID:       "urn:uuid:00000000-0000-4000-8000-000000000001",
		ClientID:             "oaiapp_test",
		Issuer:               "https://auth.openai.com",
		Subject:              "sub-test",
		Email:                "user@example.com",
		AccessToken:          "at-valid",
		RefreshToken:         "rt-valid",
		Scopes:               []string{"openid", "offline_access", siwc.PlanUsageScope},
		AccessTokenExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunSIWCQueryRequestAndUsage(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer at-valid" {
			t.Errorf("unexpected auth header")
		}
		var req struct {
			Model        string `json:"model"`
			Instructions string `json:"instructions"`
			Store        bool   `json:"store"`
			Stream       bool   `json:"stream"`
			Reasoning    struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
			Input []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"input"`
			Text struct {
				Format struct {
					Type   string          `json:"type"`
					Strict bool            `json:"strict"`
					Schema json.RawMessage `json:"schema"`
				} `json:"format"`
			} `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.Model != CodexQueryModel || req.Store || !req.Stream || req.Reasoning.Effort != QueryEffort {
			t.Errorf("unexpected request settings: %+v", req)
		}
		if req.Instructions != strings.TrimSpace(querySystemPrompt) {
			t.Errorf("instructions mismatch")
		}
		if len(req.Input) != 1 || req.Input[0].Role != "user" || !strings.Contains(req.Input[0].Content, "<current_user_prompt>test prompt</current_user_prompt>") {
			t.Errorf("unexpected input: %+v", req.Input)
		}
		if req.Text.Format.Type != "json_schema" || !req.Text.Format.Strict || len(req.Text.Format.Schema) == 0 {
			t.Errorf("unexpected text format: %+v", req.Text.Format)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: response.output_text.delta\n")
		fmt.Fprint(w, `data: {"type":"response.output_text.delta","delta":"{\"entities\":[\"repo-alpha\"],\"queries\":[\"topic edit\"]}"}`+"\n\n")
		fmt.Fprint(w, "event: response.completed\n")
		fmt.Fprint(w, `data: {"type":"response.completed","response":{"model":"gpt-6.2-sol","usage":{"input_tokens":8110,"input_tokens_details":{"cached_tokens":5120},"output_tokens":33}}}`+"\n\n")
	}))
	defer srv.Close()

	credsPath := seedSIWCTestCreds(t, t.TempDir(), now)
	client := siwc.NewClient(credsPath)
	client.ResponsesURL = srv.URL
	client.Now = func() time.Time { return now }

	res, metrics, cleanup, err := runSIWCQueryWithClient(context.Background(), client, QueryInput{
		Entities: []string{"repo-alpha"},
		Prompt:   "test prompt",
	}, 5*time.Second)
	cleanup()
	if err != nil {
		t.Fatalf("runSIWCQueryWithClient failed: %v", err)
	}
	if calls.Load() != 1 || !slices.Equal(res.Entities, []string{"repo-alpha"}) || !slices.Equal(res.Queries, []string{"topic edit"}) {
		t.Fatalf("calls=%d res=%+v", calls.Load(), res)
	}
	if u := metrics.Tokens; u.InputTokens != 2990 || u.CacheReadInputTokens != 5120 || u.OutputTokens != 33 {
		t.Fatalf("unexpected usage: %+v", u)
	}
}

func TestRunSIWCQueryErrorsAndNoRetry(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	missingClient := siwc.NewClient(filepath.Join(t.TempDir(), "missing.json"))
	missingClient.Now = func() time.Time { return now }
	if _, _, _, err := runSIWCQueryWithClient(context.Background(), missingClient, QueryInput{Prompt: "hi"}, time.Second); !errors.Is(err, siwc.ErrSignedOut) {
		t.Fatalf("missing creds err = %v, want siwc.ErrSignedOut", err)
	}

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"response.failed","response":{"error":{"code":"subscription_sharing_usage_limit_exceeded"}}}`+"\n\n")
	}))
	defer srv.Close()

	credsPath := seedSIWCTestCreds(t, t.TempDir(), now)
	client := siwc.NewClient(credsPath)
	client.ResponsesURL = srv.URL
	client.Now = func() time.Time { return now }
	_, _, _, err := runSIWCQueryWithClient(context.Background(), client, QueryInput{Prompt: "hi"}, time.Second)
	if err == nil || !strings.Contains(err.Error(), "subscription_sharing_usage_limit_exceeded") || errors.Is(err, siwc.ErrSignedOut) {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 (no retry)", calls.Load())
	}
}
