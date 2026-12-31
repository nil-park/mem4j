package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/nil-park/mem4j/internal/distill"
)

// runBaseline marks the conversations that never had a successful run as
// distilled up to now.
func runBaseline(ctx context.Context, logger *slog.Logger, args []string) error {
	if len(args) > 0 {
		return errors.New("baseline takes no arguments")
	}
	records, err := openStore()
	if err != nil {
		return err
	}
	return records.saveBaselines(ctx, logger)
}

// saveBaselines goes on after a failure, so that a second run only has to
// cover the rest.
func (s store) saveBaselines(ctx context.Context, logger *slog.Logger) error {
	conversations, records, err := s.list(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, p := range distill.ListProgress(conversations, records) {
		if ctx.Err() != nil {
			failures = append(failures, ctx.Err())
			break
		}
		if p.Succeeded {
			continue
		}
		lastItem, err := s.saveBaseline(ctx, p.Session)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", distill.SessionDir(p.Harness, p.ID), err))
			continue
		}
		logger.Info("baseline saved", "harness", p.Harness, "session", p.ID, "lastItem", lastItem)
	}
	return errors.Join(failures...)
}

func (s store) saveBaseline(ctx context.Context, of distill.Session) (lastItem int, err error) {
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	conv, err := s.loadConversation(ctx, of.Harness, of.ID)
	if err != nil {
		return 0, err
	}
	run, err := distill.Skipped(conv, "자동 정제를 시작하는 기준점이다. 여기까지의 내용은 정제하지 않는다.")
	if err != nil {
		return 0, err
	}
	return run.Section.LastItem, s.saveRun(run, conv.Items)
}
