// Package vertex calls the Vertex AI embedding model.
package vertex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	Dimensions         = 768
	CloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"
	TaskTypeDocument   = "RETRIEVAL_DOCUMENT"
	TaskTypeQuery      = "RETRIEVAL_QUERY"
	HTTPTimeout        = 20 * time.Second
	embeddingModel     = "gemini-embedding-2"
	endpointFmt        = "https://aiplatform.googleapis.com/v1/projects/%s/locations/global/publishers/google/models/%s:embedContent"
	maxEmbedRespBytes  = 4 << 20
)

type Embedder struct {
	Endpoint string
	Client   *http.Client
}

// NewEmbedder expects a client that attaches Google credentials.
func NewEmbedder(client *http.Client, projectID string) *Embedder {
	return &Embedder{Endpoint: fmt.Sprintf(endpointFmt, projectID, embeddingModel), Client: client}
}

// StatusError is an HTTP error from Vertex AI. Body can quote the input text.
type StatusError struct {
	Code int
	Body string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("Vertex AI embedContent returned HTTP %d: %s", e.Code, e.Body)
}

type embedRequest struct {
	Content              embedContent `json:"content"`
	TaskType             string       `json:"taskType,omitempty"`
	OutputDimensionality int          `json:"outputDimensionality"`
}

type embedContent struct {
	Parts []embedPart `json:"parts"`
}

type embedPart struct {
	Text string `json:"text"`
}

type embedResponse struct {
	Embedding struct {
		Values []float64 `json:"values"`
	} `json:"embedding"`
}

func (e *Embedder) Embed(ctx context.Context, text, taskType string) ([]float64, error) {
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("embedding input text cannot be empty")
	}
	payload, err := json.Marshal(embedRequest{
		Content:              embedContent{Parts: []embedPart{{Text: text}}},
		TaskType:             taskType,
		OutputDimensionality: Dimensions,
	})
	if err != nil {
		return nil, fmt.Errorf("encode embed request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("build embed request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := e.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call Vertex AI embedContent: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxEmbedRespBytes))
	if err != nil {
		return nil, fmt.Errorf("read embed response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &StatusError{Code: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	var parsed embedResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode embed response: %w", err)
	}
	if len(parsed.Embedding.Values) != Dimensions {
		return nil, fmt.Errorf("expected %d embedding dimensions, got %d", Dimensions, len(parsed.Embedding.Values))
	}
	return parsed.Embedding.Values, nil
}
