package main

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nil-park/mem4j/internal/gcs"
)

// fakeJobs fails every distill job without leaving a record.
type fakeJobs struct {
	running  map[string]bool
	duration time.Duration
	waitErr  error
	started  []string
	// manualAfter starts a distill job by hand during that many jobs.
	manualAfter int
}

func (f *fakeJobs) isRunning(_ context.Context, job, _ string) (bool, error) {
	return f.running[job] || job == "distill" && f.manualAfter > 0 && len(f.started) == f.manualAfter, nil
}

func (f *fakeJobs) start(_ context.Context, _ string, args []string) (string, error) {
	f.started = append(f.started, strings.TrimPrefix(args[2], "-session="))
	return "execution", nil
}

func (f *fakeJobs) wait(context.Context, string) (bool, error) {
	time.Sleep(f.duration)
	return false, f.waitErr
}

func TestOrchestratorRun(t *testing.T) {
	down := errors.New("down")
	for name, c := range map[string]struct {
		jobs    fakeJobs
		pingErr error
		started []string
		wantErr error
		idle    bool // nothing to distill
	}{
		"one attempt each":           {fakeJobs{duration: time.Minute}, nil, []string{"a", "b", "c"}, nil, false},
		"manual job in between":      {fakeJobs{manualAfter: 1}, nil, []string{"a"}, nil, false},
		"no ping without work":       {fakeJobs{}, down, nil, nil, true},
		"another orchestrator":       {fakeJobs{running: map[string]bool{"own": true}}, nil, nil, nil, false},
		"manual distill job":         {fakeJobs{running: map[string]bool{"distill": true}}, nil, nil, nil, false},
		"no start after the window":  {fakeJobs{duration: 40 * time.Minute}, nil, []string{"a", "b"}, nil, false},
		"ChatGPT is not available":   {fakeJobs{}, down, nil, down, false},
		"unknown state of a started": {fakeJobs{waitErr: down}, nil, []string{"a"}, down, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				o := orchestrator{
					logger: slog.New(slog.DiscardHandler), jobs: &c.jobs, distillJob: "distill", ownJob: "own",
					list: func(context.Context) (conversations, records []gcs.Object, err error) {
						if c.idle {
							return nil, nil, nil
						}
						for _, id := range []string{"a", "b", "c"} {
							conversations = append(conversations, gcs.Object{Name: "transcripts/agy/" + id + ".jsonl.gz"})
						}
						return conversations, nil, nil
					},
					pingChatGPT: func(context.Context) error { return c.pingErr },
				}
				if err := o.run(t.Context()); !errors.Is(err, c.wantErr) {
					t.Errorf("err = %v, want %v", err, c.wantErr)
				}
				if !slices.Equal(c.jobs.started, c.started) {
					t.Errorf("started = %v, want %v", c.jobs.started, c.started)
				}
			})
		})
	}
}
