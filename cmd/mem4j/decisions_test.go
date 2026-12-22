package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/claudecli"
)

func TestBuildDecisionQuestionsSanitizesKeysAndIncludesFields(t *testing.T) {
	longKey := "statement:" + strings.Repeat("가a", 40)
	questions, idToKey := buildDecisionQuestions([]decisionCandidate{
		{
			TypedKey:   longKey,
			Title:      "Hook timeout rule",
			Entities:   []string{"mem4j", "repo-a"},
			OccurredAt: "2026-12-20T01:02:03Z",
			Body:       "Applies 10s limit.",
		},
	})
	if len(questions) != 1 || len(idToKey) != 1 {
		t.Fatalf("unexpected map sizes: %d / %d", len(questions), len(idToKey))
	}
	keyPattern := regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	for qid, q := range questions {
		if !keyPattern.MatchString(qid) {
			t.Fatalf("invalid question key %q", qid)
		}
		if idToKey[qid] != longKey {
			t.Fatalf("idToKey[%q] = %q, want %q", qid, idToKey[qid], longKey)
		}
		if q.Type != "noul" {
			t.Fatalf("question type = %q, want noul", q.Type)
		}
		for _, want := range []string{"Hook timeout rule", "mem4j, repo-a", "2026-12-20T01:02:03Z", "Applies 10s limit."} {
			if !strings.Contains(q.Instructions, want) {
				t.Fatalf("instructions missing %q:\n%s", want, q.Instructions)
			}
		}
	}
}

func TestBuildDecisionInputIncludesTurnsDirAndPrompt(t *testing.T) {
	in := buildDecisionInput("C:/Git/repo-a", []claudecli.QueryTurn{
		{User: "prev user", Assistant: "prev assistant"},
		{User: "user only"},
	}, "current prompt")
	for _, want := range []string{
		"<working_directory>C:/Git/repo-a</working_directory>",
		"<user>prev user</user>",
		"<assistant>prev assistant</assistant>",
		"<user>user only</user>",
		"<current_user_prompt>current prompt</current_user_prompt>",
	} {
		if !strings.Contains(in, want) {
			t.Fatalf("input missing %q:\n%s", want, in)
		}
	}
}

func TestVertexDecideSuccessRetryAndErrors(t *testing.T) {
	origDelay := decisionRetryDelay
	decisionRetryDelay = time.Millisecond
	t.Cleanup(func() { decisionRetryDelay = origDelay })

	t.Run("success parses full-range noul and pricing", func(t *testing.T) {
		var gotReq decisionRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
				t.Errorf("decode request: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"answers":{"c0":{"type":"noul","noul":0.997},"c1":{"type":"noul","noul":0.004}},"usage":{"total_input_tokens":1000000,"total_output_tokens":0,"total_tokens":1000000}}`))
		}))
		defer srv.Close()

		v := &vertexEmbedder{decisionEndpoint: srv.URL, client: srv.Client()}
		res, err := v.Decide(context.Background(), "input", []decisionCandidate{
			{TypedKey: "statement:s1", Title: "t1"},
			{TypedKey: "event:e1", Title: "t2"},
		})
		if err != nil {
			t.Fatalf("Decide failed: %v", err)
		}
		if gotReq.Model != "gemini-decision-2" || gotReq.Input != "input" || len(gotReq.Questions) != 2 {
			t.Fatalf("unexpected request: %+v", gotReq)
		}
		if res.Scores["statement:s1"] != 0.997 || res.Scores["event:e1"] != 0.004 {
			t.Fatalf("unexpected scores: %+v", res.Scores)
		}
		if res.InputTokens != 1_000_000 || res.OutputTokens != 0 || math.Abs(res.CostUSD-0.10) > 1e-12 {
			t.Fatalf("unexpected usage/cost: %+v", res)
		}
	})

	t.Run("retries once on 429 and succeeds", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte("rate limited"))
				return
			}
			_, _ = w.Write([]byte(`{"answers":{"c0":{"type":"noul","noul":0.7}},"usage":{"total_input_tokens":100}}`))
		}))
		defer srv.Close()

		v := &vertexEmbedder{decisionEndpoint: srv.URL, client: srv.Client()}
		res, err := v.Decide(context.Background(), "in", []decisionCandidate{{TypedKey: "statement:s1"}})
		if err != nil || calls.Load() != 2 || res.Scores["statement:s1"] != 0.7 {
			t.Fatalf("calls=%d res=%+v err=%v", calls.Load(), res, err)
		}
	})

	t.Run("retries once on 5xx then fails", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream down"))
		}))
		defer srv.Close()

		v := &vertexEmbedder{decisionEndpoint: srv.URL, client: srv.Client()}
		if _, err := v.Decide(context.Background(), "in", []decisionCandidate{{TypedKey: "statement:s1"}}); err == nil || calls.Load() != 2 || !strings.Contains(err.Error(), "502") {
			t.Fatalf("expected 502 after 2 attempts, calls=%d err=%v", calls.Load(), err)
		}
	})

	t.Run("does not retry on 400", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("bad arg"))
		}))
		defer srv.Close()

		v := &vertexEmbedder{decisionEndpoint: srv.URL, client: srv.Client()}
		if _, err := v.Decide(context.Background(), "in", []decisionCandidate{{TypedKey: "statement:s1"}}); err == nil || calls.Load() != 1 {
			t.Fatalf("expected single attempt on 400, calls=%d err=%v", calls.Load(), err)
		}
	})

	t.Run("prompt_feedback block fails without retry", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			_, _ = w.Write([]byte(`{"prompt_feedback":{"block_reason":"safety","block_reason_message":"blocked"}}`))
		}))
		defer srv.Close()

		v := &vertexEmbedder{decisionEndpoint: srv.URL, client: srv.Client()}
		if _, err := v.Decide(context.Background(), "in", []decisionCandidate{{TypedKey: "statement:s1"}}); err == nil || calls.Load() != 1 || !strings.Contains(err.Error(), "safety") {
			t.Fatalf("expected safety block without retry, calls=%d err=%v", calls.Load(), err)
		}
	})

	t.Run("empty answers fails without retry", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			_, _ = w.Write([]byte(`{"answers":{}}`))
		}))
		defer srv.Close()

		v := &vertexEmbedder{decisionEndpoint: srv.URL, client: srv.Client()}
		if _, err := v.Decide(context.Background(), "in", []decisionCandidate{{TypedKey: "statement:s1"}}); err == nil || calls.Load() != 1 {
			t.Fatalf("expected empty answers error without retry, calls=%d err=%v", calls.Load(), err)
		}
	})
}
