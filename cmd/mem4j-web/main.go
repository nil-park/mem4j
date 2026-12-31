// Command mem4j-web serves the web viewer of saved sessions on Cloud Run. The
// service must require a login, because the viewer has none.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nil-park/mem4j/internal/cloudlog"
	"github.com/nil-park/mem4j/internal/gcs"
	"github.com/nil-park/mem4j/internal/recalllog"
	"github.com/nil-park/mem4j/internal/web"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const (
	bucketEnv       = "MEM4J_BUCKET"
	logKeyPath      = "/secrets/log-key/log-key.txt"
	defaultPort     = "8080"
	shutdownTimeout = 8 * time.Second // Cloud Run kills the instance 10 seconds after SIGTERM.
)

var readScopes = []string{
	"https://www.googleapis.com/auth/devstorage.read_only",
	"https://www.googleapis.com/auth/logging.read",
}

// commit is set by the Dockerfile.
var commit = "dev"

func main() {
	logger := cloudlog.New(os.Stdout)
	if err := run(logger); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cipher, err := recalllog.ReadCipher(logKeyPath)
	if err != nil {
		return err
	}
	bucket := os.Getenv(bucketEnv)
	if bucket == "" {
		return fmt.Errorf("%s is not set", bucketEnv)
	}
	creds, err := google.FindDefaultCredentials(ctx, readScopes...)
	if err != nil {
		return fmt.Errorf("find Google credentials: %w", err)
	}
	if creds.ProjectID == "" {
		return errors.New("Google credentials have no project ID")
	}
	client := oauth2.NewClient(ctx, creds.TokenSource)
	server := &web.Server{
		Bucket: &gcs.Bucket{Client: client, BaseURL: gcs.DefaultBaseURL, Name: bucket},
		Logs:   &web.Logs{Client: client, BaseURL: web.LogsBaseURL, ProjectID: creds.ProjectID},
		Cipher: cipher,
		Commit: commit,
		Logger: logger,
	}
	handler, err := server.Handler()
	if err != nil {
		return err
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = defaultPort
	}
	httpServer := &http.Server{
		Addr:              net.JoinHostPort("", port),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      web.RequestTimeout + 5*time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	served := make(chan error, 1)
	go func() { served <- httpServer.ListenAndServe() }()

	select {
	case err := <-served:
		return fmt.Errorf("listen on port %s: %w", port, err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}
