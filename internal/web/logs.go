package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/recalllog"
)

const (
	LogsBaseURL = "https://logging.googleapis.com"

	logPageSize      = 1000 // the most that Cloud Logging returns
	maxLogPageBytes  = 64 << 20
	recallService    = "mem4j"
	orchestrateJob   = "mem4j-orchestrate"
	orchestrateSince = 24 * time.Hour
	// A prompt can wait in the queue, and a session can start long before its
	// first prompt.
	recallsBefore = 7 * 24 * time.Hour
	// Cloud Logging keeps entries this long, and searching further back is slow
	// enough to time out.
	logRetention = 30 * 24 * time.Hour
)

// Logs reads the entries of one Google Cloud project.
type Logs struct {
	Client    *http.Client
	BaseURL   string
	ProjectID string
}

type logEntry struct {
	Timestamp   time.Time
	JSONPayload json.RawMessage
}

func recallsSince(sessionStart, now time.Time) time.Time {
	since, oldest := sessionStart.Add(-recallsBefore), now.Add(-logRetention)
	if since.Before(oldest) {
		return oldest
	}
	return since
}

func (l *Logs) recallEntries(ctx context.Context, sessionID string, since time.Time) ([]logEntry, error) {
	filter := fmt.Sprintf(`resource.type="cloud_run_revision"
resource.labels.service_name=%q
timestamp>=%q
jsonPayload.sessionId=%q
jsonPayload.message=(%q OR %q OR %q)`,
		recallService, since.UTC().Format(time.RFC3339), sessionID,
		recalllog.Query, recalllog.Decision, recalllog.Inject)
	var entries []logEntry
	for token := ""; ; {
		page, next, err := l.list(ctx, filter, "timestamp asc", logPageSize, token)
		if err != nil {
			return nil, err
		}
		entries = append(entries, page...)
		if next == "" {
			return entries, nil
		}
		token = next
	}
}

type cycle struct {
	Time  time.Time `json:"time"`
	Error string    `json:"error,omitempty"`
}

// lastCycle returns nil when no cycle of the orchestrator ended recently.
func (l *Logs) lastCycle(ctx context.Context, now time.Time) (*cycle, error) {
	filter := fmt.Sprintf(`resource.type="cloud_run_job"
resource.labels.job_name=%q
timestamp>=%q
jsonPayload.message=(%q OR %q)`,
		orchestrateJob, now.Add(-orchestrateSince).UTC().Format(time.RFC3339), distill.CycleFinishedLog, distill.JobFailedLog)
	for token := ""; ; {
		page, next, err := l.list(ctx, filter, "timestamp desc", 1, token)
		if err != nil {
			return nil, err
		}
		if len(page) > 0 {
			var payload struct{ Message, Error string }
			if err := json.Unmarshal(page[0].JSONPayload, &payload); err != nil {
				return nil, fmt.Errorf("decode the last cycle: %w", err)
			}
			last := &cycle{Time: page[0].Timestamp}
			if payload.Message == distill.JobFailedLog {
				last.Error = payload.Error
			}
			return last, nil
		}
		if next == "" {
			return nil, nil
		}
		token = next // Cloud Logging returns an empty page when a search takes long.
	}
}

func (l *Logs) list(ctx context.Context, filter, order string, pageSize int, token string) (entries []logEntry, next string, err error) {
	raw, err := json.Marshal(map[string]any{
		"resourceNames": []string{"projects/" + l.ProjectID},
		"filter":        filter, "orderBy": order, "pageSize": pageSize, "pageToken": token,
	})
	if err != nil {
		return nil, "", fmt.Errorf("encode Cloud Logging request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.BaseURL+"/v2/entries:list", bytes.NewReader(raw))
	if err != nil {
		return nil, "", fmt.Errorf("build Cloud Logging request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := l.Client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("call Cloud Logging: %w", err)
	}
	defer resp.Body.Close()
	raw, err = io.ReadAll(io.LimitReader(resp.Body, maxLogPageBytes))
	if err != nil {
		return nil, "", fmt.Errorf("read Cloud Logging response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error struct{ Message string }
		}
		_ = json.Unmarshal(raw, &failure) // The HTTP status alone is enough when the body is not JSON.
		return nil, "", fmt.Errorf("Cloud Logging returned HTTP %d %s", resp.StatusCode, failure.Error.Message)
	}
	var page struct {
		Entries       []logEntry
		NextPageToken string
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, "", errors.New("Cloud Logging response is not valid JSON")
	}
	return page.Entries, page.NextPageToken, nil
}
