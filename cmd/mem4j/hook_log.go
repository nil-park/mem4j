package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/nil-park/mem4j/internal/claudecli"
)

const maxHookLogBytes int64 = 5 * 1024 * 1024

type hookTokenUsage struct {
	Input           int `json:"input,omitempty"`
	CacheCreation   int `json:"cacheCreation,omitempty"`
	CacheCreation5m int `json:"cacheCreation5m,omitempty"`
	CacheCreation1h int `json:"cacheCreation1h,omitempty"`
	CacheRead       int `json:"cacheRead,omitempty"`
	Output          int `json:"output,omitempty"`
}

func tokenUsageFromCLI(u claudecli.TokenUsage) *hookTokenUsage {
	if u.IsZero() {
		return nil
	}
	return &hookTokenUsage{
		Input:           u.InputTokens,
		CacheCreation5m: u.CacheCreation5m(),
		CacheCreation1h: u.CacheCreation1h(),
		CacheRead:       u.CacheReadInputTokens,
		Output:          u.OutputTokens,
	}
}

func addTokenUsage(dst **hookTokenUsage, u claudecli.TokenUsage) {
	if u.IsZero() {
		return
	}
	if *dst == nil {
		*dst = &hookTokenUsage{}
	}
	(*dst).Input += u.InputTokens
	(*dst).CacheCreation5m += u.CacheCreation5m()
	(*dst).CacheCreation1h += u.CacheCreation1h()
	(*dst).CacheRead += u.CacheReadInputTokens
	(*dst).Output += u.OutputTokens
}

type hookStaleAsyncRecall struct {
	Turn  int      `json:"turn"`
	Query string   `json:"query,omitempty"`
	Keys  []string `json:"keys,omitempty"`
}

type hookLogEntry struct {
	Timestamp          string                 `json:"ts"`
	Event              string                 `json:"event"`
	Turn               int                    `json:"turn,omitempty"`
	PromptOrdinal      int                    `json:"promptOrdinal,omitempty"`
	Status             string                 `json:"status"`
	Reason             string                 `json:"reason,omitempty"`
	ToolName           string                 `json:"toolName,omitempty"`
	ActiveScopes       []string               `json:"activeScopes,omitempty"`
	ActiveEntities     []string               `json:"activeEntities,omitempty"`
	MissingEntities    []string               `json:"missingEntities,omitempty"`
	MatchedKeys        []string               `json:"matchedKeys,omitempty"`
	DroppedKeys        []string               `json:"droppedKeys,omitempty"`
	QueryMs            int64                  `json:"queryMs,omitempty"`
	QueryModel         string                 `json:"queryModel,omitempty"`
	QueryTokens        *hookTokenUsage        `json:"queryTokens,omitempty"`
	QueryCostUSD       float64                `json:"queryCostUsd,omitempty"`
	QueryEntities      []string               `json:"queryEntities,omitempty"`
	QueryTerms         []string               `json:"queryTerms,omitempty"`
	QueryError         string                 `json:"queryError,omitempty"`
	SIWCCheckMs        *int64                 `json:"siwcCheckMs,omitempty"`
	SIWCCheckError     string                 `json:"siwcCheckError,omitempty"`
	DecisionMs         int64                  `json:"decisionMs,omitempty"`
	DecisionModel      string                 `json:"decisionModel,omitempty"`
	DecisionTokens     *hookTokenUsage        `json:"decisionTokens,omitempty"`
	DecisionCostUSD    float64                `json:"decisionCostUsd,omitempty"`
	DecisionCandidates []string               `json:"decisionCandidates,omitempty"`
	DecisionScores     map[string]float64     `json:"decisionScores,omitempty"`
	DecisionKept       []string               `json:"decisionKept,omitempty"`
	DecisionDropped    []string               `json:"decisionDropped,omitempty"`
	DecisionFallback   bool                   `json:"decisionFallback,omitempty"`
	DecisionError      string                 `json:"decisionError,omitempty"`
	AsyncInjectedKeys  []string               `json:"asyncInjectedKeys,omitempty"`
	AsyncQueries       []string               `json:"asyncQueries,omitempty"`
	StaleAsyncRecalls  []hookStaleAsyncRecall `json:"staleAsyncRecalls,omitempty"`
	JudgeCandidates    []string               `json:"judgeCandidates,omitempty"`
	JudgeKept          []string               `json:"judgeKept,omitempty"`
	JudgeDropped       []string               `json:"judgeDropped,omitempty"`
	Augment            *bool                  `json:"augment,omitempty"`
	WorkerStarted      bool                   `json:"workerStarted,omitempty"`
	Trigger            string                 `json:"trigger,omitempty"`
	Queued             bool                   `json:"queued,omitempty"`
	TurnRange          string                 `json:"turnRange,omitempty"`
	ChangeCount        int                    `json:"changeCount,omitempty"`
	ProposalCount      int                    `json:"proposalCount,omitempty"`
	GatherMs           int64                  `json:"distillMs,omitempty"`
	GatherModel        string                 `json:"distillModel,omitempty"`
	GatherTokens       *hookTokenUsage        `json:"distillTokens,omitempty"`
	AugmentedQuery     string                 `json:"augmentedQuery,omitempty"`
	ResultWritten      bool                   `json:"resultWritten,omitempty"`
	TopScore           float64                `json:"topScore,omitempty"`
	JudgeMs            int64                  `json:"judgeMs,omitempty"`
	JudgeModel         string                 `json:"judgeModel,omitempty"`
	JudgeTokens        *hookTokenUsage        `json:"judgeTokens,omitempty"`
	JudgeCostUSD       float64                `json:"judgeCostUsd,omitempty"`
	AugmentMs          int64                  `json:"augmentMs,omitempty"`
	AugmentModel       string                 `json:"augmentModel,omitempty"`
	AugmentTokens      *hookTokenUsage        `json:"augmentTokens,omitempty"`
	AugmentCostUSD     float64                `json:"augmentCostUsd,omitempty"`
	Prompts            int                    `json:"prompts,omitempty"`
	UploadBytes        int                    `json:"uploadBytes,omitempty"`
	RecallMs           int64                  `json:"recallMs,omitempty"`
	DurationMs         int64                  `json:"durationMs"`
	Error              string                 `json:"error,omitempty"`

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
