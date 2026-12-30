// Package gcs reads and writes objects of one Cloud Storage bucket.
package gcs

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
	"time"
)

const (
	DefaultBaseURL = "https://storage.googleapis.com"

	maxJSONBytes   = 4 << 20
	maxObjectBytes = 64 << 20
)

var (
	ErrNotFound = errors.New("Cloud Storage object not found")
	ErrChanged  = errors.New("the Cloud Storage object changed during the request")
)

type statusError struct {
	code    int
	message string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("Cloud Storage returned HTTP %d %s", e.code, e.message)
}

// IsTemporary reports whether the same request can succeed later.
func IsTemporary(err error) bool {
	var status *statusError
	if errors.As(err, &status) {
		return status.code == http.StatusTooManyRequests || status.code >= http.StatusInternalServerError
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// Bucket has no time limits of its own, so give every call a context with one.
type Bucket struct {
	Client  *http.Client
	BaseURL string
	Name    string
}

type Object struct {
	Name       string
	Generation string // changes whenever the object is replaced
	Updated    time.Time
	Metadata   map[string]string
}

const objectFields = "name,generation,updated,metadata"

func (b *Bucket) Stat(ctx context.Context, name string) (Object, error) {
	var object Object
	err := b.getJSON(ctx, b.objectURL(name)+"?fields="+objectFields, &object)
	return object, err
}

// Read returns ErrNotFound when the object no longer has the generation.
func (b *Bucket) Read(ctx context.Context, name, generation string) ([]byte, error) {
	return b.get(ctx, b.objectURL(name)+"?alt=media&generation="+url.QueryEscape(generation), maxObjectBytes)
}

// List returns all objects with the prefix in ascending order of their names.
func (b *Bucket) List(ctx context.Context, prefix string) ([]Object, error) {
	var objects []Object
	query := url.Values{"prefix": {prefix}, "fields": {"items(" + objectFields + "),nextPageToken"}}
	for {
		var page struct {
			Items         []Object
			NextPageToken string
		}
		if err := b.getJSON(ctx, fmt.Sprintf("%s/storage/v1/b/%s/o?%s", b.BaseURL, url.PathEscape(b.Name), query.Encode()), &page); err != nil {
			return nil, err
		}
		objects = append(objects, page.Items...)
		if page.NextPageToken == "" {
			return objects, nil
		}
		query.Set("pageToken", page.NextPageToken)
	}
}

type WriteOptions struct {
	ContentType string
	Metadata    map[string]string
	// IfGeneration makes Write return ErrChanged unless the object has this
	// generation, or does not exist for "0". Empty means always replace it.
	IfGeneration string
}

func (b *Bucket) Write(ctx context.Context, name string, data []byte, opts WriteOptions) error {
	// No contentEncoding: Cloud Storage would then decompress downloads.
	object, err := json.Marshal(struct {
		Name        string            `json:"name"`
		ContentType string            `json:"contentType"`
		Metadata    map[string]string `json:"metadata,omitempty"`
	}{name, opts.ContentType, opts.Metadata})
	if err != nil {
		return fmt.Errorf("encode Cloud Storage metadata: %w", err)
	}
	var body bytes.Buffer
	parts := multipart.NewWriter(&body)
	for _, part := range []struct {
		contentType string
		data        []byte
	}{{"application/json; charset=utf-8", object}, {opts.ContentType, data}} {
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
	target := fmt.Sprintf("%s/upload/storage/v1/b/%s/o?uploadType=multipart&fields=generation", b.BaseURL, url.PathEscape(b.Name))
	if opts.IfGeneration != "" {
		target += "&ifGenerationMatch=" + url.QueryEscape(opts.IfGeneration)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, &body)
	if err != nil {
		return fmt.Errorf("build Cloud Storage request: %w", err)
	}
	req.Header.Set("Content-Type", "multipart/related; boundary="+parts.Boundary())
	_, err = b.do(req, maxJSONBytes)
	return err
}

func (b *Bucket) objectURL(name string) string {
	return fmt.Sprintf("%s/storage/v1/b/%s/o/%s", b.BaseURL, url.PathEscape(b.Name), url.PathEscape(name))
}

func (b *Bucket) getJSON(ctx context.Context, target string, out any) error {
	raw, err := b.get(ctx, target, maxJSONBytes)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("Cloud Storage response is not valid JSON")
	}
	return nil
}

func (b *Bucket) get(ctx context.Context, target string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build Cloud Storage request: %w", err)
	}
	return b.do(req, maxBytes)
}

func (b *Bucket) do(req *http.Request, maxBytes int64) ([]byte, error) {
	resp, err := b.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call Cloud Storage: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read Cloud Storage response: %w", err)
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("Cloud Storage response is larger than %d bytes", maxBytes)
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return raw, nil
	case http.StatusNotFound:
		return nil, ErrNotFound
	case http.StatusPreconditionFailed:
		return nil, ErrChanged
	}
	var failure struct {
		Error struct{ Message string }
	}
	_ = json.Unmarshal(raw, &failure) // The HTTP status alone is enough when the body is not JSON.
	return nil, &statusError{resp.StatusCode, failure.Error.Message}
}
