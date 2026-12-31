package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
)

const (
	loadTimeout          = 2 * time.Minute
	conversationAttempts = 3
	// saveTimeout is below the 10 seconds that Cloud Run waits after SIGTERM.
	saveTimeout = 8 * time.Second
)

// retryDelays suit the limit of one write per second to the same object.
var retryDelays = []time.Duration{time.Second, 2 * time.Second}

type store struct{ bucket *gcs.Bucket }

// loadConversation reads one consistent copy, which later uploads do not
// affect.
func (s store) loadConversation(ctx context.Context, harness conversation.Harness, sessionID string) (distill.Conversation, error) {
	conv := distill.Conversation{Harness: harness, SessionID: sessionID}
	name := conversation.ObjectName(harness, sessionID)
	for range conversationAttempts {
		object, err := retry(ctx, func() (gcs.Object, error) { return s.bucket.Stat(ctx, name) })
		if err != nil {
			return conv, fmt.Errorf("find %s: %w", name, err)
		}
		data, err := s.read(ctx, name, object.Generation)
		if errors.Is(err, gcs.ErrNotFound) {
			continue // An upload replaced it in the meantime.
		}
		if err != nil {
			return conv, err
		}
		conv.Generation = object.Generation
		if conv.RulesVersion, err = strconv.Atoi(object.Metadata[conversation.RulesVersionMetaKey]); err != nil {
			return conv, fmt.Errorf("read the rules version of %s: %w", name, err)
		}
		if err := json.Unmarshal([]byte(object.Metadata[conversation.WorkDirsMetaKey]), &conv.WorkDirs); err != nil {
			return conv, fmt.Errorf("read the work directories of %s: %w", name, err)
		}
		conv.Items, err = conversation.Decode(bytes.NewReader(data))
		return conv, err
	}
	return conv, fmt.Errorf("%s was replaced during every one of %d attempts", name, conversationAttempts)
}

// loadRuns returns the records from the newest one back to the latest that
// succeeded.
func (s store) loadRuns(ctx context.Context, harness conversation.Harness, sessionID string) ([]distill.Run, error) {
	prefix := distill.RecordPrefix + distill.SessionDir(harness, sessionID) + "/"
	records, err := s.listFolder(ctx, prefix)
	if err != nil {
		return nil, err
	}
	var runs []distill.Run
	for _, record := range slices.Backward(records) { // Folder names are start times.
		if path.Base(record.Name) != distill.RecordFile {
			continue
		}
		data, err := s.read(ctx, record.Name, record.Generation)
		if err != nil {
			return nil, err
		}
		var run distill.Run
		if err := json.Unmarshal(data, &run); err != nil {
			return nil, fmt.Errorf("decode %s: %w", record.Name, err)
		}
		runs = append(runs, run)
		if run.Status == distill.StatusOK {
			break
		}
	}
	return runs, nil
}

// list returns every conversation and every file of the records.
func (s store) list(ctx context.Context) (conversations, records []gcs.Object, err error) {
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	if conversations, err = s.listFolder(ctx, conversation.ObjectPrefix); err != nil {
		return nil, nil, err
	}
	records, err = s.listFolder(ctx, distill.RecordPrefix)
	return conversations, records, err
}

func (s store) listFolder(ctx context.Context, prefix string) ([]gcs.Object, error) {
	objects, err := retry(ctx, func() ([]gcs.Object, error) { return s.bucket.List(ctx, prefix) })
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", prefix, err)
	}
	return objects, nil
}

// saveRun has its own time limit, because it must also work after SIGTERM.
func (s store) saveRun(run distill.Run, items []conversation.Item) error {
	ctx, cancel := context.WithTimeout(context.Background(), saveTimeout)
	defer cancel()
	raw, err := json.Marshal(run)
	if err != nil {
		return fmt.Errorf("encode %s: %w", distill.RecordFile, err)
	}
	dir := distill.RecordPrefix + run.Dir() + "/"
	metadata := map[string]string{
		distill.StatusMetaKey:     string(run.Status),
		distill.GenerationMetaKey: run.Generation,
		distill.CompleteMetaKey:   strconv.FormatBool(run.Section.LastItem == len(items)),
	}
	if err := s.write(ctx, dir+distill.RecordFile, raw, gcs.WriteOptions{ContentType: "application/json; charset=utf-8", Metadata: metadata}); err != nil {
		return err
	}
	if run.Status == distill.StatusRunning {
		return nil
	}
	return s.write(ctx, dir+"report.md", []byte(run.Markdown(items)), gcs.WriteOptions{ContentType: "text/markdown; charset=utf-8"})
}

func (s store) read(ctx context.Context, name, generation string) ([]byte, error) {
	data, err := retry(ctx, func() ([]byte, error) { return s.bucket.Read(ctx, name, generation) })
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return data, nil
}

func (s store) write(ctx context.Context, name string, data []byte, opts gcs.WriteOptions) error {
	_, err := retry(ctx, func() (struct{}, error) {
		return struct{}{}, s.bucket.Write(ctx, name, data, opts)
	})
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

func retry[T any](ctx context.Context, call func() (T, error)) (T, error) {
	for attempt := 0; ; attempt++ {
		out, err := call()
		if err == nil || attempt == len(retryDelays) || !gcs.IsTemporary(err) {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, err
		case <-time.After(retryDelays[attempt]):
		}
	}
}
