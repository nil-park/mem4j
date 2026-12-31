package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"sync"
	"time"

	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
)

const maxRunReads = 4 // at once

var runNamePattern = regexp.MustCompile(`^[0-9A-Z.]{1,40}$`)

// runView leaves out what the tools returned, which can be large.
type runView struct {
	Name       string         `json:"name"`
	StartedAt  time.Time      `json:"startedAt"`
	FinishedAt *time.Time     `json:"finishedAt,omitempty"`
	State      distill.State  `json:"state"`
	Section    distillSection `json:"section"`
	Model      string         `json:"model"`
	CostUSD    float64        `json:"costUsd"`
	Error      string         `json:"error,omitempty"`
	Note       string         `json:"note,omitempty"`
	Report     string         `json:"report,omitempty"`
	Changes    []changeView   `json:"changes"`
	ToolCalls  int            `json:"toolCalls"`

	tokens distill.Tokens
}

type distillSection struct {
	FirstPrompt int `json:"firstPrompt"`
	LastPrompt  int `json:"lastPrompt"`
}

type changeView struct {
	Tool            string               `json:"tool"`
	Status          distill.ChangeStatus `json:"status"`
	Name            string               `json:"name,omitempty"` // of the memory
	Key             string               `json:"key,omitempty"`
	Reason          string               `json:"reason"`
	EvidencePrompts []int                `json:"evidencePrompts"`
	AfterError      string               `json:"afterError,omitempty"`
	Fields          []fieldView          `json:"fields"`
}

type fieldView struct {
	Name  string   `json:"name"`
	Lines []string `json:"lines"` // start with "-" or "+"
}

func newRunView(run distill.Run, saved gcs.Object, now time.Time) runView {
	view := runView{
		Name: path.Base(path.Dir(saved.Name)), StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
		Section: distillSection{run.Section.FirstPrompt, run.Section.LastPrompt},
		Model:   run.Model, CostUSD: run.CostUSD, Error: run.Error, Note: run.Note, Report: run.Report,
		Changes: []changeView{}, ToolCalls: len(run.ToolCalls),
	}
	switch {
	case run.Status == distill.StatusOK:
		view.State = distill.StateDone
	case run.Status == distill.StatusRunning && now.Sub(saved.Updated) < distill.JobTimeLimit:
		view.State = distill.StateRunning
	default:
		view.State = distill.StateFailed
	}
	for _, call := range run.ModelCalls {
		view.tokens.Input += call.Tokens.Input
		view.tokens.CacheRead += call.Tokens.CacheRead
		view.tokens.CacheWrite += call.Tokens.CacheWrite
		view.tokens.Output += call.Tokens.Output
	}
	for _, change := range run.Changes() {
		name, key := change.Memory()
		c := changeView{
			Tool: change.Tool, Status: change.Status, Name: name, Key: key, Reason: change.Reason,
			EvidencePrompts: change.EvidencePrompts, AfterError: change.AfterError, Fields: []fieldView{},
		}
		// Without the state after the change, every field would look deleted.
		if change.Status == distill.ChangeOK && change.AfterError == "" {
			for _, field := range change.Fields() {
				c.Fields = append(c.Fields, fieldView{field.Name, field.DiffLines()})
			}
		}
		view.Changes = append(view.Changes, c)
	}
	return view
}

// loadRuns returns the oldest run first.
func (s *Server) loadRuns(ctx context.Context, session distill.Session) ([]runView, error) {
	records, err := s.Bucket.List(ctx, distill.RecordPrefix+distill.SessionDir(session.Harness, session.ID)+"/")
	if err != nil {
		return nil, err
	}
	var saved []gcs.Object
	for _, record := range records {
		if path.Base(record.Name) == distill.RecordFile {
			saved = append(saved, record)
		}
	}
	views, errs := make([]runView, len(saved)), make([]error, len(saved))
	slots := make(chan struct{}, maxRunReads)
	var wg sync.WaitGroup
	for i, record := range saved {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			run, err := s.readRun(ctx, record.Name)
			if err != nil {
				errs[i] = err
				return
			}
			views[i] = newRunView(run, record, time.Now())
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return views, nil
}

func (s *Server) readRun(ctx context.Context, name string) (distill.Run, error) {
	var run distill.Run
	_, data, err := s.readObject(ctx, name)
	if err != nil {
		return run, err
	}
	if err := json.Unmarshal(data, &run); err != nil {
		return run, fmt.Errorf("decode %s: %w", name, err)
	}
	return run, nil
}

type toolView struct {
	Tool       string          `json:"tool"`
	Arguments  json.RawMessage `json:"arguments"`
	Output     string          `json:"output,omitempty"`
	Error      string          `json:"error,omitempty"`
	DurationMs int64           `json:"durationMs"`
}

func (s *Server) loadRunTools(ctx context.Context, r *http.Request) (any, error) {
	session, err := requestedSession(r)
	if err != nil {
		return nil, err
	}
	name := r.PathValue("run")
	if !runNamePattern.MatchString(name) {
		return nil, errNotFound
	}
	run, err := s.readRun(ctx, distill.RecordPrefix+distill.SessionDir(session.Harness, session.ID)+"/"+name+"/"+distill.RecordFile)
	if err != nil {
		return nil, err
	}
	tools := []toolView{}
	for _, call := range run.ToolCalls {
		tools = append(tools, toolView{call.Tool, call.Arguments, call.Output, call.Error, call.DurationMs})
	}
	return map[string][]toolView{"tools": tools}, nil
}
