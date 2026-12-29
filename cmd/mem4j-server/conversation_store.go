package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"time"

	"github.com/nil-park/mem4j/internal/remote"
)

const (
	storageURL           = "https://storage.googleapis.com"
	conversationAttempts = 3
	maxStorageBodyBytes  = 256 << 10
)

var (
	errFewerPrompts    = errors.New("the conversation has fewer prompts than the saved one")
	errObjectChanged   = errors.New("the saved conversation changed during the request")
	errStorageNotFound = errors.New("Cloud Storage object not found")
)

// conversationStore keeps one Cloud Storage object per session.
type conversationStore struct {
	client  *http.Client
	baseURL string
	bucket  string
}

// newConversationStore copies client without its timeout, because uploads can
// take longer than the other calls. The context of each request limits them.
func newConversationStore(client *http.Client, bucket string) *conversationStore {
	storageClient := *client
	storageClient.Timeout = 0
	return &conversationStore{client: &storageClient, baseURL: storageURL, bucket: bucket}
}

type savedConversation struct {
	generation   string // "0" when there is no object, which matches ifGenerationMatch
	readAt       time.Time
	prompts      int
	rulesVersion int
}

// Save replaces the saved conversation. It reports outdated when a newer one
// is already there.
func (s *conversationStore) Save(ctx context.Context, in remote.SaveConversationRequest) (outdated bool, err error) {
	name := fmt.Sprintf("transcripts/%s/%s.jsonl.gz", in.Harness, in.SessionID)
	for range conversationAttempts {
		saved, err := s.stat(ctx, name)
		if err != nil {
			return false, err
		}
		if !in.ReadAt.After(saved.readAt) {
			return true, nil
		}
		// A new version of the rules can count fewer prompts, but the same
		// rules never do, because transcripts only grow.
		if in.Prompts < saved.prompts && in.RulesVersion <= saved.rulesVersion {
			return false, fmt.Errorf("%w: %d instead of %d", errFewerPrompts, in.Prompts, saved.prompts)
		}
		err = s.upload(ctx, name, saved.generation, in)
		if !errors.Is(err, errObjectChanged) {
			return false, err
		}
	}
	return false, errObjectChanged
}

func (s *conversationStore) stat(ctx context.Context, name string) (savedConversation, error) {
	target := fmt.Sprintf("%s/storage/v1/b/%s/o/%s?fields=generation,metadata", s.baseURL, url.PathEscape(s.bucket), url.PathEscape(name))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return savedConversation{}, fmt.Errorf("build Cloud Storage request: %w", err)
	}
	var object struct {
		Generation string            `json:"generation"`
		Metadata   map[string]string `json:"metadata"`
	}
	err = s.do(req, &object)
	if errors.Is(err, errStorageNotFound) {
		return savedConversation{generation: "0"}, nil
	}
	if err != nil {
		return savedConversation{}, err
	}
	saved := savedConversation{generation: object.Generation}
	var errs [3]error
	saved.readAt, errs[0] = time.Parse(time.RFC3339Nano, object.Metadata["readAt"])
	saved.prompts, errs[1] = strconv.Atoi(object.Metadata["prompts"])
	saved.rulesVersion, errs[2] = strconv.Atoi(object.Metadata["rulesVersion"])
	if err := errors.Join(errs[:]...); err != nil || saved.generation == "" {
		return savedConversation{}, fmt.Errorf("saved conversation %s has invalid metadata: %w", name, err)
	}
	return saved, nil
}

func (s *conversationStore) upload(ctx context.Context, name, generation string, in remote.SaveConversationRequest) error {
	workDirs, err := json.Marshal(in.WorkDirs)
	if err != nil {
		return fmt.Errorf("encode work directories: %w", err)
	}
	// No contentEncoding: Cloud Storage would then decompress downloads.
	object, err := json.Marshal(map[string]any{
		"name":        name,
		"contentType": "application/gzip",
		"metadata": map[string]string{
			"readAt":       in.ReadAt.UTC().Format(time.RFC3339Nano),
			"prompts":      strconv.Itoa(in.Prompts),
			"rulesVersion": strconv.Itoa(in.RulesVersion),
			"workDirs":     string(workDirs),
		},
	})
	if err != nil {
		return fmt.Errorf("encode Cloud Storage metadata: %w", err)
	}
	var body bytes.Buffer
	parts := multipart.NewWriter(&body)
	for _, part := range []struct {
		contentType string
		data        []byte
	}{{"application/json; charset=utf-8", object}, {"application/gzip", in.Data}} {
		w, err := parts.CreatePart(textproto.MIMEHeader{"Content-Type": {part.contentType}})
		if err != nil {
			return fmt.Errorf("build Cloud Storage upload: %w", err)
		}
		if _, err := w.Write(part.data); err != nil {
			return fmt.Errorf("build Cloud Storage upload: %w", err)
		}
	}
	if err := parts.Close(); err != nil {
		return fmt.Errorf("build Cloud Storage upload: %w", err)
	}
	target := fmt.Sprintf("%s/upload/storage/v1/b/%s/o?uploadType=multipart&fields=generation&ifGenerationMatch=%s", s.baseURL, url.PathEscape(s.bucket), generation)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, &body)
	if err != nil {
		return fmt.Errorf("build Cloud Storage request: %w", err)
	}
	req.Header.Set("Content-Type", "multipart/related; boundary="+parts.Boundary())
	return s.do(req, nil)
}

func (s *conversationStore) do(req *http.Request, out any) error {
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("call Cloud Storage: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxStorageBodyBytes))
	if err != nil {
		return fmt.Errorf("read Cloud Storage response: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return errStorageNotFound
	case http.StatusPreconditionFailed:
		return errObjectChanged
	default:
		var failure struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &failure) // The HTTP status alone is enough when the body is not JSON.
		return fmt.Errorf("Cloud Storage returned HTTP %d %s", resp.StatusCode, failure.Error.Message)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("Cloud Storage response is not valid JSON")
	}
	return nil
}
