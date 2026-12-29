package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nil-park/mem4j/internal/vertex"
	"golang.org/x/oauth2/google"
)

const (
	taskTypeDocument = vertex.TaskTypeDocument
	taskTypeQuery    = vertex.TaskTypeQuery
)

func defaultGCPCredentialsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "mem4j", ".secrets", "gcp.json"), nil
}

func newVertexEmbedder(ctx context.Context, credPath string) (*vertex.Embedder, error) {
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
	return vertex.NewEmbedder(client, meta.ProjectID), nil
}
