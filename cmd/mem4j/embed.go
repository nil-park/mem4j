package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/nil-park/mem4j/internal/vertex"
	"golang.org/x/oauth2/google"
)

const (
	embeddingDimensions = vertex.Dimensions
	vertexDecisionsFmt  = "https://aiplatform.googleapis.com/v1beta1/projects/%s/locations/global/decisions"
	taskTypeDocument    = vertex.TaskTypeDocument
	taskTypeQuery       = vertex.TaskTypeQuery
	shortIDAlphabet     = "abcdefghijklmnopqrstuvwxyz234567"
	shortIDLength       = 10
)

func defaultGCPCredentialsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "mem4j", ".secrets", "gcp.json"), nil
}

func generateShortID() (string, error) {
	var raw [7]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate short id: %w", err)
	}
	var bits uint64
	for _, b := range raw {
		bits = (bits << 8) | uint64(b)
	}
	out := make([]byte, shortIDLength)
	for i := range out {
		out[i] = shortIDAlphabet[bits&31]
		bits >>= 5
	}
	return string(out), nil
}

type vertexEmbedder struct {
	*vertex.Embedder
	decisionEndpoint string
	client           *http.Client
}

func newVertexEmbedder(ctx context.Context, credPath string) (*vertexEmbedder, error) {
	if credPath == "" {
		var err error
		credPath, err = defaultGCPCredentialsPath()
		if err != nil {
			return nil, err
		}
	}
	raw, err := os.ReadFile(credPath)
	if err != nil {
		return nil, fmt.Errorf("read GCP credentials %s: %w", credPath, err)
	}
	var meta struct {
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("parse GCP credentials %s: %w", credPath, err)
	}
	if strings.TrimSpace(meta.ProjectID) == "" {
		return nil, fmt.Errorf("%s: project_id is missing", credPath)
	}
	cfg, err := google.JWTConfigFromJSON(raw, vertex.CloudPlatformScope)
	if err != nil {
		return nil, fmt.Errorf("load GCP service account %s: %w", credPath, err)
	}
	client := cfg.Client(ctx)
	client.Timeout = vertex.HTTPTimeout
	return &vertexEmbedder{
		Embedder:         vertex.NewEmbedder(client, meta.ProjectID),
		decisionEndpoint: fmt.Sprintf(vertexDecisionsFmt, meta.ProjectID),
		client:           client,
	}, nil
}
