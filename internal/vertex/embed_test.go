package vertex

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbedderEmbed(t *testing.T) {
	wantVec := make([]float64, Dimensions)
	wantVec[0] = 0.25
	wantVec[Dimensions-1] = 0.75

	var gotReq embedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"embedding": map[string]any{"values": wantVec},
		})
	}))
	defer srv.Close()

	emb := &Embedder{Endpoint: srv.URL, Client: srv.Client()}
	vec, err := emb.Embed(context.Background(), "when committing code", TaskTypeDocument)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if gotReq.OutputDimensionality != Dimensions || gotReq.TaskType != TaskTypeDocument {
		t.Errorf("request = %+v", gotReq)
	}
	if len(gotReq.Content.Parts) != 1 || gotReq.Content.Parts[0].Text != "when committing code" {
		t.Errorf("request parts = %+v", gotReq.Content.Parts)
	}
	if len(vec) != Dimensions || vec[0] != 0.25 || vec[Dimensions-1] != 0.75 {
		t.Errorf("unexpected vector len=%d first=%v last=%v", len(vec), vec[0], vec[len(vec)-1])
	}
}

func TestEmbedderErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad-status" {
			http.Error(w, "permission denied", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"embedding": map[string]any{"values": []float64{0.1, 0.2}},
		})
	}))
	defer srv.Close()

	emb := &Embedder{Endpoint: srv.URL + "/bad-status", Client: srv.Client()}
	if _, err := emb.Embed(context.Background(), "   ", TaskTypeQuery); err == nil {
		t.Error("expected error for blank text")
	}
	if _, err := emb.Embed(context.Background(), "hello", TaskTypeQuery); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Errorf("bad status err = %v, want HTTP 403", err)
	}
	emb.Endpoint = srv.URL + "/bad-dims"
	if _, err := emb.Embed(context.Background(), "hello", TaskTypeQuery); err == nil || !strings.Contains(err.Error(), "expected 768") {
		t.Errorf("bad dims err = %v, want dimension mismatch", err)
	}
}
