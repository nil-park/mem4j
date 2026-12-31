// Command mem4j-distill-job distills saved conversations into memories. Its
// subcommands run as Cloud Run jobs.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/nil-park/mem4j/internal/cloudlog"
	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
	"github.com/nil-park/mem4j/internal/remote"
	"golang.org/x/oauth2/google"
)

const (
	serverURLEnv = "MEM4J_SERVER_URL"
	bucketEnv    = "MEM4J_BUCKET"
	apiKeyPath   = "/secrets/api-key/api-key.txt"
	storageScope = "https://www.googleapis.com/auth/devstorage.read_write"
)

func main() {
	logger := cloudlog.New(os.Stdout)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, logger, os.Args[1:]); err != nil {
		logger.Error(distill.JobFailedLog, "args", os.Args[1:], "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "distill":
			return runDistill(ctx, logger, args[1:])
		case "orchestrate":
			return runOrchestrate(ctx, logger, args[1:])
		case "baseline":
			return runBaseline(ctx, logger, args[1:])
		}
	}
	return errors.New("usage: mem4j-distill-job <distill|orchestrate|baseline>")
}

func openStore() (store, error) {
	bucket := os.Getenv(bucketEnv)
	if bucket == "" {
		return store{}, fmt.Errorf("%s is not set", bucketEnv)
	}
	client, err := googleClient(storageScope)
	return store{&gcs.Bucket{Client: client, BaseURL: gcs.DefaultBaseURL, Name: bucket}}, err
}

func openServer() (*remote.Client, error) {
	server, err := remote.NewClient(os.Getenv(serverURLEnv), apiKeyPath)
	if err != nil {
		return nil, fmt.Errorf("%w (set %s)", err, serverURLEnv)
	}
	return server, nil
}

// googleClient takes no context, because the client must still work after
// SIGTERM to save the record.
func googleClient(scope string) (*http.Client, error) {
	client, err := google.DefaultClient(context.Background(), scope)
	if err != nil {
		return nil, fmt.Errorf("find Google credentials: %w", err)
	}
	return client, nil
}
