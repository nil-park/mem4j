package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/openaiprice"
	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/recalllog"
	"github.com/nil-park/mem4j/internal/remote"
)

// recallSource identifies the session and hook run behind a record.
type recallSource struct {
	harness   conversation.Harness
	sessionID string
	recallID  string
}

func (r recallSource) valid() bool {
	return r.harness.Valid() && conversation.ValidSessionID(r.sessionID) && recalllog.ValidID(r.recallID)
}

func (s *server) logRecall(ctx context.Context, in remote.RecallRequest, out recall.Output) {
	src := recallSource{harness: in.Harness, sessionID: in.SessionID, recallID: in.RecallID}
	if !src.valid() {
		return // A hook run by hand has no session.
	}
	now := time.Now()
	if out.QueryModel != "" || out.QueryError != "" {
		attrs := []slog.Attr{slog.String("model", out.QueryModel), slog.Int64("ms", out.QueryMs)}
		if t := out.QueryTokens; t != nil {
			attrs = append(attrs, slog.Any("tokens", recalllog.Tokens(*t)),
				slog.Float64("costUsd", openaiprice.Cost(out.QueryModel, t.Input, t.CacheRead, t.Output)))
		}
		s.logRecord(ctx, recalllog.Query, now, src, recalllog.Body{
			Error: out.QueryError, Entities: out.QueryEntities, Terms: out.QueryTerms,
		}, attrs...)
	}
	if out.DecisionModel != "" || out.DecisionError != "" {
		attrs := []slog.Attr{slog.String("model", out.DecisionModel), slog.Int64("ms", out.DecisionMs),
			slog.Float64("threshold", recall.DecisionThreshold)}
		if t := out.DecisionTokens; t != nil {
			attrs = append(attrs, slog.Any("tokens", recalllog.Tokens(*t)), slog.Float64("costUsd", out.DecisionCostUSD))
		}
		titles := make(map[string]string, len(out.MatchedStatements)+len(out.MatchedEvents))
		for _, st := range out.MatchedStatements {
			titles["statement:"+st.Key] = st.Title
		}
		for _, ev := range out.MatchedEvents {
			titles["event:"+ev.Key] = ev.Title
		}
		memories := func(keys []string) []recalllog.Memory {
			list := make([]recalllog.Memory, 0, len(keys))
			for _, key := range keys {
				m := recalllog.Memory{Key: key, Title: titles[key]}
				if score, ok := out.DecisionScores[key]; ok {
					m.Score = &score
				}
				list = append(list, m)
			}
			return list
		}
		s.logRecord(ctx, recalllog.Decision, now, src, recalllog.Body{
			Error: out.DecisionError, Kept: memories(out.DecisionKept), Dropped: memories(out.DecisionDropped),
		}, attrs...)
	}
}

// logRecord leaves out the record when it cannot encrypt the body.
func (s *server) logRecord(ctx context.Context, message string, at time.Time, src recallSource, body recalllog.Body, attrs ...slog.Attr) {
	sealed, err := s.recallCipher.Seal(message, src.recallID, body)
	if err != nil {
		s.logger.Error("encrypt recall record failed", "error", err)
		return
	}
	// Cloud Logging takes the entry time from the record, so an injection is
	// found at the time it happened.
	record := slog.NewRecord(at, slog.LevelInfo, message, 0)
	record.AddAttrs(
		slog.String("harness", string(src.harness)),
		slog.String("sessionId", src.sessionID),
		slog.String("recallId", src.recallID),
		slog.Bool("failed", body.Error != ""),
	)
	record.AddAttrs(attrs...)
	record.AddAttrs(slog.String("body", sealed))
	if err := s.logger.Handler().Handle(ctx, record); err != nil {
		s.logger.Error("write recall record failed", "error", err)
	}
}

func (s *server) handleSaveInjections(w http.ResponseWriter, r *http.Request) {
	var in remote.SaveInjectionsRequest
	if !s.decodeRequest(w, r, &in) {
		return
	}
	valid := len(in.Injections) > 0 && len(in.Injections) <= remote.MaxInjections
	for _, inj := range in.Injections {
		src := recallSource{harness: in.Harness, sessionID: in.SessionID, recallID: inj.RecallID}
		valid = valid && src.valid() && !inj.Time.IsZero() && inj.HookEvent != ""
	}
	if !valid {
		s.writeJSON(w, http.StatusBadRequest, remote.Failure{Error: "injections request is incomplete"})
		return
	}
	for _, inj := range in.Injections {
		src := recallSource{harness: in.Harness, sessionID: in.SessionID, recallID: inj.RecallID}
		s.logRecord(r.Context(), recalllog.Inject, inj.Time, src, recalllog.Body{Error: inj.Error, Text: inj.Text},
			slog.String("hookEvent", inj.HookEvent),
			slog.Int64("durationMs", inj.DurationMs),
			slog.String("promptId", inj.PromptID),
			slog.Bool("cancelled", inj.Cancelled),
			slog.String("cutFile", inj.CutFile),
			slog.Bool("instructionsOmitted", inj.InstructionsOmitted),
		)
	}
	s.writeJSON(w, http.StatusOK, struct{}{})
}
