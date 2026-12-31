package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/gcs"
	"github.com/nil-park/mem4j/internal/remote"
)

const conversationAttempts = 3

var errFewerPrompts = errors.New("the conversation has fewer prompts than the saved one")

// conversationStore keeps one Cloud Storage object per session.
type conversationStore struct{ bucket *gcs.Bucket }

// newConversationStore copies client without its timeout, because uploads can
// take longer than the other calls. The context of each request limits them.
func newConversationStore(client *http.Client, bucket string) *conversationStore {
	storageClient := *client
	storageClient.Timeout = 0
	return &conversationStore{&gcs.Bucket{Client: &storageClient, BaseURL: gcs.DefaultBaseURL, Name: bucket}}
}

type savedConversation struct {
	generation   string // "0" when there is no object
	readAt       time.Time
	prompts      int
	rulesVersion int
}

// Save replaces the saved conversation. It reports outdated when a newer one
// is already there.
func (s *conversationStore) Save(ctx context.Context, in remote.SaveConversationRequest) (outdated bool, err error) {
	workDirs, err := json.Marshal(in.WorkDirs)
	if err != nil {
		return false, fmt.Errorf("encode work directories: %w", err)
	}
	name := conversation.ObjectName(in.Harness, in.SessionID)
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
		err = s.bucket.Write(ctx, name, in.Data, gcs.WriteOptions{
			ContentType: "application/gzip",
			Metadata: map[string]string{
				"readAt":                         in.ReadAt.UTC().Format(time.RFC3339Nano),
				conversation.PromptsMetaKey:      strconv.Itoa(in.Prompts),
				conversation.RulesVersionMetaKey: strconv.Itoa(in.RulesVersion),
				conversation.WorkDirsMetaKey:     string(workDirs),
			},
			IfGeneration: saved.generation,
		})
		if !errors.Is(err, gcs.ErrChanged) {
			return false, err
		}
	}
	return false, gcs.ErrChanged
}

func (s *conversationStore) stat(ctx context.Context, name string) (savedConversation, error) {
	object, err := s.bucket.Stat(ctx, name)
	if errors.Is(err, gcs.ErrNotFound) {
		return savedConversation{generation: "0"}, nil
	}
	if err != nil {
		return savedConversation{}, err
	}
	saved := savedConversation{generation: object.Generation}
	var errs [3]error
	saved.readAt, errs[0] = time.Parse(time.RFC3339Nano, object.Metadata["readAt"])
	saved.prompts, errs[1] = strconv.Atoi(object.Metadata[conversation.PromptsMetaKey])
	saved.rulesVersion, errs[2] = strconv.Atoi(object.Metadata[conversation.RulesVersionMetaKey])
	if err := errors.Join(errs[:]...); err != nil || saved.generation == "" {
		return savedConversation{}, fmt.Errorf("saved conversation %s has invalid metadata: %w", name, err)
	}
	return saved, nil
}
