package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxHookLogBytes     int64 = 5 * 1024 * 1024
	sessionLogRetention       = 30 * 24 * time.Hour
)

type hookTokenUsage struct {
	Input     int `json:"input,omitempty"`
	CacheRead int `json:"cacheRead,omitempty"`
	Output    int `json:"output,omitempty"`
}

type hookLogEntry struct {
	Timestamp          string             `json:"ts"`
	Event              string             `json:"event"`
	Turn               int                `json:"turn,omitempty"`
	PromptOrdinal      int                `json:"promptOrdinal,omitempty"`
	Status             string             `json:"status"`
	Reason             string             `json:"reason,omitempty"`
	ActiveScopes       []string           `json:"activeScopes,omitempty"`
	ActiveEntities     []string           `json:"activeEntities,omitempty"`
	MissingEntities    []string           `json:"missingEntities,omitempty"`
	MatchedKeys        []string           `json:"matchedKeys,omitempty"`
	DroppedKeys        []string           `json:"droppedKeys,omitempty"`
	QueryMs            int64              `json:"queryMs,omitempty"`
	QueryModel         string             `json:"queryModel,omitempty"`
	QueryTokens        *hookTokenUsage    `json:"queryTokens,omitempty"`
	QueryCostUSD       float64            `json:"queryCostUsd,omitempty"`
	QueryEntities      []string           `json:"queryEntities,omitempty"`
	QueryTerms         []string           `json:"queryTerms,omitempty"`
	QueryError         string             `json:"queryError,omitempty"`
	SIWCCheckMs        *int64             `json:"siwcCheckMs,omitempty"`
	SIWCCheckError     string             `json:"siwcCheckError,omitempty"`
	DecisionMs         int64              `json:"decisionMs,omitempty"`
	DecisionModel      string             `json:"decisionModel,omitempty"`
	DecisionTokens     *hookTokenUsage    `json:"decisionTokens,omitempty"`
	DecisionCostUSD    float64            `json:"decisionCostUsd,omitempty"`
	DecisionCandidates []string           `json:"decisionCandidates,omitempty"`
	DecisionScores     map[string]float64 `json:"decisionScores,omitempty"`
	DecisionKept       []string           `json:"decisionKept,omitempty"`
	DecisionDropped    []string           `json:"decisionDropped,omitempty"`
	DecisionFallback   bool               `json:"decisionFallback,omitempty"`
	DecisionError      string             `json:"decisionError,omitempty"`
	TopScore           float64            `json:"topScore,omitempty"`
	Prompts            int                `json:"prompts,omitempty"`
	UploadBytes        int                `json:"uploadBytes,omitempty"`
	RecallMs           int64              `json:"recallMs,omitempty"`
	DurationMs         int64              `json:"durationMs"`
	Error              string             `json:"error,omitempty"`

	// PromptHash and RecallID find the prompt and the injected text in the
	// transcript after the turn ends.
	PromptHash          string   `json:"promptHash,omitempty"`
	RecallID            string   `json:"recallId,omitempty"`
	InjectedChars       int      `json:"injectedChars,omitempty"`
	InstructionsOmitted bool     `json:"instructionsOmitted,omitempty"`
	SentRecallIDs       []string `json:"sentRecallIds,omitempty"`
}

func resolveHookLogPath(sharedLogPath, sessionID string) (string, bool, error) {
	if sharedLogPath == "" {
		var err error
		sharedLogPath, err = defaultHookLogPath()
		if err != nil {
			return "", false, err
		}
	}
	if sessionID == "" {
		return sharedLogPath, true, nil
	}
	return filepath.Join(filepath.Dir(sharedLogPath), "logs", sanitizeStateID(sessionID)+".jsonl"), false, nil
}

// pruneSessionLogs keeps the log of the current session, because a resumed
// session can still have injections to send.
func pruneSessionLogs(sharedLogPath, sessionID string, now time.Time) {
	path, shared, err := resolveHookLogPath(sharedLogPath, sessionID)
	if err != nil || shared {
		return
	}
	pruneStaleFiles(filepath.Dir(path), path, sessionLogRetention, now, func(name string) bool {
		return strings.HasSuffix(name, ".jsonl")
	})
}

func appendHookLog(logPath, sessionID string, entry hookLogEntry) {
	appendHookLogWithLimit(logPath, sessionID, entry, maxHookLogBytes)
}

func appendHookLogWithLimit(logPath, sessionID string, entry hookLogEntry, maxBytes int64) {
	targetPath, rotate, err := resolveHookLogPath(logPath, sessionID)
	if err != nil {
		return
	}
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
		return
	}
	if rotate {
		rotateHookLogIfNeeded(targetPath, maxBytes)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(entry); err != nil {
		return
	}
	f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(buf.Bytes())
}

func rotateHookLogIfNeeded(logPath string, maxBytes int64) {
	if maxBytes <= 0 {
		return
	}
	info, err := os.Stat(logPath)
	if err != nil || info.Size() < maxBytes {
		return
	}
	// os.Rename replaces an existing backup on POSIX and Windows alike;
	// avoiding a prior Remove preserves the backup if Rename fails.
	_ = os.Rename(logPath, logPath+".1")
}

func appendEntryError(entry *hookLogEntry, err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	if entry.Error == "" {
		entry.Error = msg
		return
	}
	entry.Error += "; " + msg
}
