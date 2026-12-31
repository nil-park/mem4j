package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
)

const sessionsPerPage = 20

type sessionSummary struct {
	Harness   conversation.Harness `json:"harness"`
	ID        string               `json:"id"`
	SavedAt   time.Time            `json:"savedAt"`
	WorkDirs  []string             `json:"workDirs"`
	Prompts   int                  `json:"prompts"`
	Distilled distill.State        `json:"distilled"`
}

func summarize(p distill.Progress, now time.Time) sessionSummary {
	return sessionSummary{
		Harness: p.Harness, ID: p.ID, SavedAt: p.Conversation.Updated, WorkDirs: workDirs(p.Conversation),
		Prompts: promptCount(p.Conversation), Distilled: p.State(now),
	}
}

// workDirs and promptCount only serve the display, so invalid metadata counts
// as missing.
func workDirs(saved gcs.Object) []string {
	var dirs []string
	_ = json.Unmarshal([]byte(saved.Metadata[conversation.WorkDirsMetaKey]), &dirs)
	return append([]string{}, dirs...) // not null in JSON
}

func promptCount(saved gcs.Object) int {
	prompts, _ := strconv.Atoi(saved.Metadata[conversation.PromptsMetaKey])
	return prompts
}

// listSessions starts with the session that was saved last.
func (s *Server) listSessions(ctx context.Context, r *http.Request) (any, error) {
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		var err error
		if offset, err = strconv.Atoi(raw); err != nil || offset < 0 {
			return nil, &requestError{http.StatusBadRequest, "offset must be a number from 0"}
		}
	}
	conversations, err := s.Bucket.List(ctx, conversation.ObjectPrefix)
	if err != nil {
		return nil, err
	}
	records, err := s.Bucket.List(ctx, distill.RecordPrefix)
	if err != nil {
		return nil, err
	}
	all := distill.ListProgress(conversations, records)
	slices.Reverse(all)
	first := min(offset, len(all))
	last := min(first+sessionsPerPage, len(all))
	out := struct {
		Sessions []sessionSummary `json:"sessions"`
		Total    int              `json:"total"`
	}{[]sessionSummary{}, len(all)}
	for _, p := range all[first:last] {
		out.Sessions = append(out.Sessions, summarize(p, time.Now()))
	}
	return out, nil
}
