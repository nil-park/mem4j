package query

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nil-park/mem4j/internal/siwc"
)

func TestCallSIWCRequestAndUsage(t *testing.T) {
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
		if req.Model != SIWCModel || req.Store || !req.Stream || req.Reasoning.Effort != Effort {
			t.Errorf("unexpected request settings: %+v", req)
		}
		if req.Instructions != strings.TrimSpace(SystemPrompt) {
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

	client := siwc.NewClientWithStore(nil)
	client.ResponsesURL = srv.URL

	res, usage, err := CallSIWC(t.Context(), client, "at-valid", Input{
		Entities: []string{"repo-alpha"},
		Prompt:   "test prompt",
	})
	if err != nil {
		t.Fatalf("CallSIWC failed: %v", err)
	}
	if calls.Load() != 1 || !slices.Equal(res.Entities, []string{"repo-alpha"}) || !slices.Equal(res.Queries, []string{"topic edit"}) {
		t.Fatalf("calls=%d res=%+v", calls.Load(), res)
	}
	if usage != (siwc.ResponsesUsage{InputTokens: 8110, CachedTokens: 5120, OutputTokens: 33}) {
		t.Fatalf("unexpected usage: %+v", usage)
	}
}

func TestCallSIWCErrorsAndNoRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"response.failed","response":{"error":{"code":"subscription_sharing_usage_limit_exceeded"}}}`+"\n\n")
	}))
	defer srv.Close()

	client := siwc.NewClientWithStore(nil)
	client.ResponsesURL = srv.URL
	_, _, err := CallSIWC(t.Context(), client, "at-valid", Input{Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "subscription_sharing_usage_limit_exceeded") || errors.Is(err, siwc.ErrSignedOut) {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 (no retry)", calls.Load())
	}
}

func TestParseOutput(t *testing.T) {
	valid := []struct {
		name string
		raw  string
		want Result
	}{
		{
			name: "plain json",
			raw:  `{"entities":["mem4j","mem4j 리포지토리"],"queries":["hook timeout"]}`,
			want: Result{Entities: []string{"mem4j", "mem4j 리포지토리"}, Queries: []string{"hook timeout"}},
		},
		{
			name: "empty arrays",
			raw:  `{"entities":[],"queries":[]}`,
			want: Result{Entities: []string{}, Queries: []string{}},
		},
		{
			name: "fenced json",
			raw:  "```json\n{\"entities\":[\"mem4j\"],\"queries\":[]}\n```",
			want: Result{Entities: []string{"mem4j"}, Queries: []string{}},
		},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseOutput(tc.raw, "test")
			if err != nil {
				t.Fatalf("ParseOutput failed: %v", err)
			}
			if !slices.Equal(got.Entities, tc.want.Entities) || !slices.Equal(got.Queries, tc.want.Queries) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"malformed", "{bad"},
		{"missing queries", `{"entities":[]}`},
		{"missing entities", `{"queries":[]}`},
		{"null entities", `{"entities":null,"queries":[]}`},
		{"wrong element type", `{"entities":[1],"queries":[]}`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ParseOutput(tc.raw, "test"); err == nil {
				t.Fatalf("expected error for %s, got %+v", tc.name, got)
			}
		})
	}
}

func TestBuildInput(t *testing.T) {
	input := BuildInput(Input{
		Entities:        []string{"mem4j", "mem4j 리포지토리"},
		DefaultEntities: []string{"mem4j"},
		ActiveScopes:    []string{"코드 작성"},
		WorkingDir:      "C:/Git/mem4j",
		Turns: []Turn{
			{User: "상태 파일 잠금 확인해줘", Assistant: "hook_state_lock.go를 확인했습니다."},
		},
		Prompt: "이거 왜 안됨?",
	})
	for _, want := range []string{
		"<entities>\nmem4j\nmem4j 리포지토리\n</entities>",
		"<default_entities>\nmem4j\n</default_entities>",
		"<active_scopes>\n코드 작성\n</active_scopes>",
		"<working_directory>C:/Git/mem4j</working_directory>",
		"<user>상태 파일 잠금 확인해줘</user>",
		"<assistant>hook_state_lock.go를 확인했습니다.</assistant>",
		"<current_user_prompt>이거 왜 안됨?</current_user_prompt>",
	} {
		if !strings.Contains(input, want) {
			t.Fatalf("BuildInput missing %q:\n%s", want, input)
		}
	}
}
