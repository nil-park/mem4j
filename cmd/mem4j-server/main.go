// Command mem4j-server recalls memories, serves memory tools over MCP, and
// saves conversations and recall records on Cloud Run.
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
	"strings"
	"syscall"
	"time"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"github.com/nil-park/mem4j/internal/cloudlog"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/recalllog"
	"github.com/nil-park/mem4j/internal/siwc"
	"github.com/nil-park/mem4j/internal/vertex"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const (
	bucketEnv       = "MEM4J_BUCKET"
	apiKeyPath      = "/secrets/api-key/api-key.txt"
	logKeyPath      = "/secrets/log-key/log-key.txt"
	neo4jPath       = "/secrets/neo4j/neo4j.txt"
	defaultPort     = "8080"
	shutdownTimeout = 8 * time.Second // Cloud Run kills the instance 10 seconds after SIGTERM.
)

func main() {
	logger := cloudlog.New(os.Stdout)
	if err := run(logger); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	startedAt := time.Now()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	apiKey, err := readAPIKey(apiKeyPath)
	if err != nil {
		return err
	}
	recallCipher, err := recalllog.ReadCipher(logKeyPath)
	if err != nil {
		return err
	}
	cred, err := graph.ReadCredentials(neo4jPath)
	if err != nil {
		return err
	}
	driver, err := neo4j.NewDriverWithContext(cred.URI, neo4j.BasicAuth(cred.Username, cred.Password, ""))
	if err != nil {
		return fmt.Errorf("create Neo4j driver: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = driver.Close(closeCtx)
	}()
	googleClient, projectID, err := newGoogleClient(ctx)
	if err != nil {
		return err
	}

	bucket := os.Getenv(bucketEnv)
	if bucket == "" {
		return fmt.Errorf("%s is not set", bucketEnv)
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = defaultPort
	}
	store := graph.NewStore(driver, cred.Database)
	embedder := vertex.NewEmbedder(googleClient, projectID)
	s := &server{
		apiKey: apiKey,
		recall: recall.Deps{
			Embed: func(ctx context.Context, text string) ([]float64, error) {
				return embedder.Embed(ctx, text, vertex.TaskTypeQuery)
			},
			Decide:           recall.NewDecider(googleClient, projectID).Decide,
			ListEntities:     store.ListEntities,
			ListStatements:   store.ListStatements,
			ListEvents:       store.ListEvents,
			RecallReminders:  store.RecallReminders,
			RecallStatements: store.RecallStatements,
			RecallEvents:     store.RecallEvents,
			ScoreByKeys:      store.ScoreByKeys,
		},
		siwc:          siwc.NewClientWithStore(newSecretStore(googleClient, projectID, logger)),
		conversations: newConversationStore(googleClient, bucket),
		memory:        &memoryTools{store: store, embed: embedder.Embed},
		recallCipher:  recallCipher,
		logger:        logger,
	}
	httpServer := &http.Server{
		Addr:              net.JoinHostPort("", port),
		Handler:           s.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      requestTimeout + 5*time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	served := make(chan error, 1)
	go func() { served <- httpServer.ListenAndServe() }()
	logger.Info("server started", "startupMs", time.Since(startedAt).Milliseconds())

	select {
	case err := <-served:
		return fmt.Errorf("listen on port %s: %w", port, err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}

func readAPIKey(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read API key: %w", err)
	}
	key := strings.TrimSpace(string(raw))
	if key == "" {
		return "", fmt.Errorf("API key file %s is empty", path)
	}
	return key, nil
}

func newGoogleClient(ctx context.Context) (client *http.Client, projectID string, err error) {
	creds, err := google.FindDefaultCredentials(ctx, vertex.CloudPlatformScope)
	if err != nil {
		return nil, "", fmt.Errorf("find Google credentials: %w", err)
	}
	if creds.ProjectID == "" {
		return nil, "", errors.New("Google credentials have no project ID")
	}
	client = oauth2.NewClient(ctx, creds.TokenSource)
	client.Timeout = vertex.HTTPTimeout
	return client, creds.ProjectID, nil
}
