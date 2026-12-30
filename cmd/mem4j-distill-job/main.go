// Command mem4j-distill-job distills the new part of one saved conversation
// into memories. It runs as a Cloud Run job.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/nil-park/mem4j/internal/cloudlog"
	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
	"golang.org/x/oauth2/google"
)

const (
	serverURLEnv = "MEM4J_SERVER_URL"
	bucketEnv    = "MEM4J_BUCKET"
	apiKeyPath   = "/secrets/api-key/api-key.txt"
	storageScope = "https://www.googleapis.com/auth/devstorage.read_write"
	effort       = "high"
)

func main() {
	harness := flag.String("harness", "", "claude, codex, or agy")
	sessionID := flag.String("session", "", "session ID")
	fromItem := flag.Int("from-item", 0, "first item to distill, instead of the one after the last successful run")
	flag.Parse()

	logger := cloudlog.New(os.Stdout).With("harness", *harness, "session", *sessionID)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, logger, conversation.Harness(*harness), *sessionID, *fromItem); err != nil {
		logger.Error("distillation failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, harness conversation.Harness, sessionID string, fromItem int) error {
	if !harness.Valid() || !conversation.ValidSessionID(sessionID) || fromItem < 0 || flag.NArg() > 0 {
		return errors.New("-harness and -session are required, and no other arguments than -from-item are allowed")
	}
	bucket := os.Getenv(bucketEnv)
	if bucket == "" {
		return fmt.Errorf("%s is not set", bucketEnv)
	}
	server, err := remote.NewClient(os.Getenv(serverURLEnv), apiKeyPath)
	if err != nil {
		return fmt.Errorf("%w (set %s)", err, serverURLEnv)
	}
	// The client must outlive ctx to save the record after SIGTERM.
	storageClient, err := google.DefaultClient(context.Background(), storageScope)
	if err != nil {
		return fmt.Errorf("find Google credentials: %w", err)
	}
	records := store{&gcs.Bucket{Client: storageClient, BaseURL: gcs.DefaultBaseURL, Name: bucket}}

	loadCtx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	conv, err := records.loadConversation(loadCtx, harness, sessionID)
	if err != nil {
		return err
	}
	runs, err := records.loadRuns(loadCtx, harness, sessionID)
	if err != nil {
		return err
	}
	firstItem, earlier, err := distill.Resume(conv.Items, runs)
	if fromItem > len(conv.Items) {
		return fmt.Errorf("-from-item %d is after the last item %d", fromItem, len(conv.Items))
	}
	if fromItem > 0 {
		firstItem, earlier, err = fromItem, distill.UnfinishedChanges(runs), nil
	}
	if err != nil {
		return fmt.Errorf("%w; choose the start with -from-item", err)
	}
	if firstItem > len(conv.Items) {
		logger.Info("nothing new to distill", "items", len(conv.Items))
		return nil
	}
	d := &distill.Distiller{
		Memory:  server,
		Respond: distill.NewChatGPTResponder(siwc.NewClientWithStore(nil), server.AccessToken),
		Model:   query.SIWCModel,
		Effort:  effort,
		Save: func(r distill.Run) error {
			if err := records.saveRun(r, conv.Items); err != nil {
				return err
			}
			if r.Status != distill.StatusRunning {
				logger.Info("section finished", "record", r.Dir(), "status", r.Status, "changes", len(r.Changes()), "costUsd", r.CostUSD)
			}
			return nil
		},
	}
	return d.Distill(ctx, conv, firstItem, earlier)
}
