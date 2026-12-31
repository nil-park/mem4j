package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/siwc"
)

const effort = "high"

// runDistill distills the new part of one conversation.
func runDistill(ctx context.Context, logger *slog.Logger, args []string) error {
	flags := flag.NewFlagSet("distill", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // The returned error is logged.
	harnessName := flags.String("harness", "", "claude, codex, or agy")
	sessionID := flags.String("session", "", "session ID")
	fromItem := flags.Int("from-item", 0, "first item to distill, instead of the one after the last successful run")
	if err := flags.Parse(args); err != nil {
		return err
	}
	harness := conversation.Harness(*harnessName)
	if !harness.Valid() || !conversation.ValidSessionID(*sessionID) || *fromItem < 0 || flags.NArg() > 0 {
		return errors.New("-harness and -session are required, and no other arguments than -from-item are allowed")
	}
	records, err := openStore()
	if err != nil {
		return err
	}
	server, err := openServer()
	if err != nil {
		return err
	}

	loadCtx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	conv, err := records.loadConversation(loadCtx, harness, *sessionID)
	if err != nil {
		return err
	}
	runs, err := records.loadRuns(loadCtx, harness, *sessionID)
	if err != nil {
		return err
	}
	if *fromItem > len(conv.Items) {
		return fmt.Errorf("-from-item %d is after the last item %d", *fromItem, len(conv.Items))
	}
	rec := &recorder{store: records, logger: logger.With("harness", harness, "session", *sessionID), items: conv.Items, failures: countFailures(runs)}
	firstItem, earlier := *fromItem, distill.UnfinishedChanges(runs)
	if firstItem == 0 {
		if firstItem, earlier, err = rec.resume(conv, runs); err != nil {
			return err
		}
	}
	if firstItem > len(conv.Items) {
		return nil
	}
	d := &distill.Distiller{
		Memory:  server,
		Respond: distill.NewChatGPTResponder(siwc.NewClientWithStore(nil), server.AccessToken),
		Model:   query.SIWCModel,
		Effort:  effort,
		Save:    rec.save,
	}
	return d.Distill(ctx, conv, firstItem, earlier)
}

// recorder saves the records of one conversation and counts the failures since
// its last success.
type recorder struct {
	store
	logger   *slog.Logger
	items    []conversation.Item
	failures int
}

// resume finds the first item to distill. It also saves a record when there is
// nothing new or no way to continue, because the orchestrator would otherwise
// choose the conversation in every cycle.
func (r *recorder) resume(conv distill.Conversation, runs []distill.Run) (firstItem int, earlier []distill.Change, err error) {
	firstItem, earlier, err = distill.Resume(conv.Items, runs)
	if err != nil {
		err = fmt.Errorf("%w; choose the start with -from-item", err)
		failed, recordErr := distill.Failed(conv, err)
		if recordErr == nil {
			recordErr = r.save(failed)
		}
		return 0, nil, errors.Join(err, recordErr)
	}
	if firstItem > len(conv.Items) {
		skipped, err := distill.Skipped(conv, "지난 정제 뒤에 대화가 다시 저장됐지만 새 내용이 없다.")
		if err != nil {
			return 0, nil, err
		}
		return firstItem, nil, r.save(skipped)
	}
	return firstItem, earlier, nil
}

func (r *recorder) save(run distill.Run) error {
	if err := r.saveRun(run, r.items); err != nil {
		return err
	}
	switch run.Status {
	case distill.StatusRunning:
		return nil
	case distill.StatusOK:
		r.failures = 0
	default:
		r.failures++
	}
	r.logger.Info("section finished", "record", run.Dir(), "status", run.Status, "changes", len(run.Changes()), "costUsd", run.CostUSD)
	if r.failures >= distill.MaxFailures {
		r.logger.Error("this conversation failed too often and is no longer distilled automatically; fix the cause and run the distill job by hand", "failures", r.failures)
	}
	return nil
}

// countFailures takes the result of loadRuns. A run that was killed is still
// recorded as running and counts too.
func countFailures(runs []distill.Run) int {
	failures := 0
	for _, run := range runs {
		if run.Status != distill.StatusOK {
			failures++
		}
	}
	return failures
}
