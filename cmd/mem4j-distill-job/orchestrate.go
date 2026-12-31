package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"time"

	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
)

const (
	// distillJobEnv is projects/<project>/locations/<region>/jobs/<job>.
	distillJobEnv = "MEM4J_DISTILL_JOB"
	// Cloud Run sets these to short names.
	ownJobEnv       = "CLOUD_RUN_JOB"
	ownExecutionEnv = "CLOUD_RUN_EXECUTION"

	// startWindow leaves time for the last distill job before the
	// orchestrator reaches its own time limit.
	startWindow = time.Hour
)

type jobRunner interface {
	isRunning(ctx context.Context, job, except string) (bool, error)
	start(ctx context.Context, job string, args []string) (execution string, err error)
	wait(ctx context.Context, execution string) (succeeded bool, err error)
}

type orchestrator struct {
	logger       *slog.Logger
	jobs         jobRunner
	distillJob   string
	ownJob       string
	ownExecution string
	list         func(ctx context.Context) (conversations, records []gcs.Object, err error)
	pingChatGPT  func(ctx context.Context) error
}

func runOrchestrate(ctx context.Context, logger *slog.Logger, args []string) error {
	if len(args) > 0 {
		return errors.New("orchestrate takes no arguments")
	}
	distillJob, ownJob, ownExecution := os.Getenv(distillJobEnv), os.Getenv(ownJobEnv), os.Getenv(ownExecutionEnv)
	if distillJob == "" || ownJob == "" || ownExecution == "" {
		return fmt.Errorf("%s, %s, and %s must be set", distillJobEnv, ownJobEnv, ownExecutionEnv)
	}
	records, err := openStore()
	if err != nil {
		return err
	}
	server, err := openServer()
	if err != nil {
		return err
	}
	client, err := googleClient(cloudRunScope)
	if err != nil {
		return err
	}
	o := orchestrator{
		logger: logger, jobs: cloudRun{client, cloudRunBaseURL},
		distillJob: distillJob, ownJob: path.Join(path.Dir(distillJob), ownJob), ownExecution: ownExecution,
		list: records.list,
		pingChatGPT: func(ctx context.Context) error {
			_, err := server.SIWCPing(ctx)
			return err
		},
	}
	return o.run(ctx)
}

// run distills one conversation after another, because two jobs that change
// the same memory at once would lose a change.
func (o orchestrator) run(ctx context.Context) error {
	start := time.Now()
	if running, err := o.jobs.isRunning(ctx, o.ownJob, o.ownExecution); err != nil {
		return err
	} else if running {
		o.logger.Info("another orchestrator is running")
		return nil
	}
	// Each conversation gets one attempt, so that one cycle cannot use up all
	// of them.
	attempted := map[distill.Session]bool{}
	for {
		// This comes before the list, so that the list has the final records.
		if running, err := o.jobs.isRunning(ctx, o.distillJob, ""); err != nil {
			return err
		} else if running {
			o.logger.Info("a distill job that this orchestrator did not start is running", "attempted", len(attempted))
			return nil
		}
		conversations, records, err := o.list(ctx)
		if err != nil {
			return err
		}
		var due []distill.Session
		stopped := 0
		for _, p := range distill.ListProgress(conversations, records) {
			if p.IsStopped() {
				stopped++
			}
			if p.IsDue() && !attempted[p.Session] {
				due = append(due, p.Session)
			}
		}
		if len(due) == 0 || time.Since(start) >= startWindow {
			o.logger.Info(distill.CycleFinishedLog, "attempted", len(attempted), "waiting", len(due), "stopped", stopped)
			return nil
		}
		// A lost login or a used-up limit must not count as a failure of every
		// conversation.
		if err := o.pingChatGPT(ctx); err != nil {
			return fmt.Errorf("ChatGPT is not available, so the cycle ends: %w", err)
		}
		attempted[due[0]] = true
		if err := o.distill(ctx, due[0]); err != nil {
			return err
		}
	}
}

// distill returns an error only when it is unknown whether the job still runs.
func (o orchestrator) distill(ctx context.Context, s distill.Session) error {
	name, err := o.jobs.start(ctx, o.distillJob, []string{"distill", "-harness=" + string(s.Harness), "-session=" + s.ID})
	if err != nil {
		return err
	}
	logger := o.logger.With("harness", s.Harness, "session", s.ID, "execution", path.Base(name))
	logger.Info("distill job started")
	succeeded, err := o.jobs.wait(ctx, name)
	if err != nil {
		return err
	}
	if !succeeded {
		logger.Warn("distill job failed")
	}
	return nil
}
