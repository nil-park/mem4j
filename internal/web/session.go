package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
)

const (
	readAttempts    = 3
	maxExcerptRunes = 160
)

var (
	errNotFound = &requestError{http.StatusNotFound, "not found"}
	errMoved    = &requestError{http.StatusConflict, "the session was saved again with other contents; refresh the page"}
)

func requestedSession(r *http.Request) (distill.Session, error) {
	session := distill.Session{Harness: conversation.Harness(r.PathValue("harness")), ID: r.PathValue("session")}
	if !session.Harness.Valid() || !conversation.ValidSessionID(session.ID) {
		return session, errNotFound
	}
	return session, nil
}

// readObject reads the current object, which can be replaced at any time.
func (s *Server) readObject(ctx context.Context, name string) (gcs.Object, []byte, error) {
	for range readAttempts {
		object, err := s.Bucket.Stat(ctx, name)
		if errors.Is(err, gcs.ErrNotFound) {
			return object, nil, errNotFound
		}
		if err != nil {
			return object, nil, err
		}
		data, err := s.Bucket.Read(ctx, name, object.Generation)
		if !errors.Is(err, gcs.ErrNotFound) {
			return object, data, err
		}
	}
	return gcs.Object{}, nil, fmt.Errorf("%s was replaced during every one of %d attempts", name, readAttempts)
}

func (s *Server) loadItems(ctx context.Context, session distill.Session) (gcs.Object, []conversation.Item, error) {
	object, data, err := s.readObject(ctx, conversation.ObjectName(session.Harness, session.ID))
	if err != nil {
		return object, nil, err
	}
	items, err := conversation.Decode(bytes.NewReader(data))
	return object, items, err
}

type sessionView struct {
	Harness  conversation.Harness `json:"harness"`
	ID       string               `json:"id"`
	SavedAt  time.Time            `json:"savedAt"`
	WorkDirs []string             `json:"workDirs"`
	Prompts  int                  `json:"prompts"`
	Timeline []timelineEntry      `json:"timeline"` // the latest first
	Usage    []usageRow           `json:"usage"`    // without the rows that could not be loaded
	// The conversation is still shown when the rest cannot be loaded.
	RecallError string `json:"recallError,omitempty"`
	RunError    string `json:"runError,omitempty"`
}

func (s *Server) loadSession(ctx context.Context, r *http.Request) (any, error) {
	session, err := requestedSession(r)
	if err != nil {
		return nil, err
	}
	object, items, err := s.loadItems(ctx, session)
	if err != nil {
		return nil, err
	}
	view := sessionView{
		Harness: session.Harness, ID: session.ID, SavedAt: object.Updated,
		WorkDirs: workDirs(object), Prompts: promptCount(object),
	}
	var recalls []*recall
	var runs []runView
	var wg sync.WaitGroup
	wg.Go(func() {
		entries, err := s.Logs.recallEntries(ctx, session.ID, recallsSince(firstTime(items, object.Updated), time.Now()))
		if err != nil {
			s.Logger.Warn("load recall records failed", "error", err)
			view.RecallError = err.Error()
			return
		}
		recalls = s.groupRecalls(entries, items, object.Updated)
	})
	wg.Go(func() {
		var err error
		if runs, err = s.loadRuns(ctx, session); err != nil {
			s.Logger.Warn("load distillation records failed", "error", err)
			view.RunError = err.Error()
		}
	})
	wg.Wait()
	view.Timeline = buildTimeline(items, recalls, runs)
	view.Usage = []usageRow{}
	if view.RecallError == "" {
		view.Usage = append(view.Usage, recallUsage(recalls)...)
	}
	if view.RunError == "" {
		view.Usage = append(view.Usage, distillUsage(runs))
	}
	if view.RecallError == "" && view.RunError == "" {
		view.Usage = append(view.Usage, totalUsage(view.Usage))
	}
	return view, nil
}

// firstTime looks at all items, because the times in Claude Code transcripts
// are not in order.
func firstTime(items []conversation.Item, fallback time.Time) time.Time {
	first := fallback
	for _, item := range items {
		if at, err := time.Parse(time.RFC3339Nano, item.Time); err == nil && at.Before(first) {
			first = at
		}
	}
	return first
}

// itemView shows a tool call together with its result. Their texts are loaded
// on demand.
type itemView struct {
	Index int               `json:"index"`
	Kind  conversation.Kind `json:"kind"`
	Time  string            `json:"time,omitempty"`
	Text  string            `json:"text,omitempty"` // an excerpt for a tool call
	HTML  string            `json:"html,omitempty"` // replaces the text of an answer
	Tool  string            `json:"tool,omitempty"`
	// Check makes sure that the index still means the same item later.
	Check       string `json:"check,omitempty"`
	Chars       int    `json:"chars,omitempty"`
	ResultIndex int    `json:"resultIndex,omitempty"` // 0 without a result, which is never the first item
	ResultCheck string `json:"resultCheck,omitempty"`
	ResultChars int    `json:"resultChars,omitempty"`
}

func viewItems(items []conversation.Item, offset int) []itemView {
	views := []itemView{}
	calls := map[string]int{} // call ID to the index in views
	for i, item := range items {
		view := itemView{Index: offset + i, Kind: item.Kind, Time: item.Time, Text: item.Text}
		switch item.Kind {
		case conversation.KindAssistant:
			if html, err := renderMarkdown(item.Text); err == nil {
				view.HTML, view.Text = html, ""
			}
		case conversation.KindToolCall:
			view.Tool, view.Text = item.Tool, excerpt(item.Text)
			view.Check, view.Chars = itemCheck(item), utf8.RuneCountInString(item.Text)
			if item.CallID != "" {
				calls[item.CallID] = len(views)
			}
		case conversation.KindToolResult:
			at, paired := calls[item.CallID]
			if !paired && item.CallID == "" && len(views) > 0 { // agy has no call IDs.
				at = len(views) - 1
				paired = views[at].Kind == conversation.KindToolCall
			}
			if paired && views[at].ResultCheck == "" {
				views[at].ResultIndex, views[at].ResultCheck = view.Index, itemCheck(item)
				views[at].ResultChars = utf8.RuneCountInString(item.Text)
				continue
			}
			view.Text, view.Check, view.Chars = excerpt(item.Text), itemCheck(item), utf8.RuneCountInString(item.Text)
		}
		views = append(views, view)
	}
	return views
}

func excerpt(text string) string {
	end := 0
	for range maxExcerptRunes {
		if end == len(text) {
			break
		}
		_, size := utf8.DecodeRuneInString(text[end:])
		end += size
	}
	short := strings.Join(strings.Fields(text[:end]), " ")
	if end < len(text) {
		short += "…"
	}
	return short
}

func itemCheck(item conversation.Item) string {
	return string(item.Kind) + "|" + item.Time + "|" + item.CallID
}

func (s *Server) loadItem(ctx context.Context, r *http.Request) (any, error) {
	session, err := requestedSession(r)
	if err != nil {
		return nil, err
	}
	index, err := strconv.Atoi(r.PathValue("item"))
	if err != nil || index < 0 {
		return nil, errNotFound
	}
	_, items, err := s.loadItems(ctx, session)
	if err != nil {
		return nil, err
	}
	if index >= len(items) || itemCheck(items[index]) != r.URL.Query().Get("check") {
		return nil, errMoved
	}
	return map[string]string{"text": items[index].Text}, nil
}
