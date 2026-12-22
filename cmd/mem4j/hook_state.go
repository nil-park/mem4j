package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const stateRetention = 7 * 24 * time.Hour

type turnState struct {
	Index        int      `json:"index,omitempty"`
	Prompt       string   `json:"prompt,omitempty"`
	InjectedKeys []string `json:"injectedKeys,omitempty"`
	Identifiers  []string `json:"identifiers,omitempty"`
}

type sessionState struct {
	Scopes              []string  `json:"scopes,omitempty"`
	ExcludedScopes      []string  `json:"excludedScopes,omitempty"`
	EntityFilter        bool      `json:"entityFilter,omitempty"`
	DefaultEntities     []string  `json:"defaultEntities,omitempty"`
	AddedEntities       []string  `json:"addedEntities,omitempty"`
	Model               string    `json:"model,omitempty"`
	InjectedKeys        []string  `json:"injectedKeys,omitempty"`
	Turn                turnState `json:"turn,omitzero"`
	LastGatheredTurn    int       `json:"lastGatheredTurn,omitempty"`
	SessionEnded        bool      `json:"sessionEnded,omitempty"`
	LastTurnKey         string    `json:"lastTurnKey,omitempty"`
	LastCheckpointCount int       `json:"lastCheckpointCount,omitempty"`
}

func (st *sessionState) applyConfiguredScopes(add, excluded []string) {
	st.Scopes = mergeScopeSlices(st.Scopes, add)
	st.ExcludedScopes = excluded
}

func (st sessionState) activeScopes(extra []string) []string {
	return excludeScopeSlices(mergeScopeSlices(st.Scopes, extra), st.ExcludedScopes)
}

func (st *sessionState) applyConfiguredEntities(restricted bool, defaults []string) {
	st.EntityFilter = restricted
	st.DefaultEntities = mergeEntitySlices(defaults, nil)
}

func (st sessionState) entityState() sessionEntityState {
	if !st.EntityFilter {
		return sessionEntityState{}
	}
	return sessionEntityState{
		enabled:  true,
		defaults: st.DefaultEntities,
		active:   mergeEntitySlices(st.DefaultEntities, st.AddedEntities),
	}
}

func resolveSessionStatePath(isAgy bool, sessionDir, sessionID, stateDirOverride string) (string, error) {
	if stateDirOverride != "" {
		if sessionID == "" {
			return "", nil
		}
		return filepath.Join(stateDirOverride, sanitizeStateID(sessionID)+".json"), nil
	}
	if trimmed := strings.TrimSpace(sessionDir); trimmed != "" {
		if isAgy {
			return filepath.Join(trimmed, "scratch", "mem4j-state.json"), nil
		}
		return filepath.Join(trimmed, "mem4j-state.json"), nil
	}
	if sessionID == "" {
		return "", nil
	}
	dir, err := defaultStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, sanitizeStateID(sessionID)+".json"), nil
}

func sanitizeStateID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() > 0 && b.Len() <= 80 {
		return b.String()
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:12])
}

func loadSessionState(path string) (sessionState, error) {
	if path == "" {
		return sessionState{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return sessionState{}, nil
		}
		return sessionState{}, err
	}
	var st sessionState
	if err := json.Unmarshal(raw, &st); err != nil {
		return sessionState{}, err
	}
	st.Scopes = mergeScopeSlices(st.Scopes, nil)
	st.ExcludedScopes = mergeScopeSlices(st.ExcludedScopes, nil)
	st.DefaultEntities = mergeEntitySlices(st.DefaultEntities, nil)
	st.AddedEntities = mergeEntitySlices(st.AddedEntities, nil)
	return st, nil
}

// saveSessionState writes to a temp file in the same directory and renames it
// so readers do not observe a half-written JSON file.
func saveSessionState(path string, st sessionState) error {
	if path == "" {
		return nil
	}
	st.Scopes = mergeScopeSlices(st.Scopes, nil)
	st.ExcludedScopes = mergeScopeSlices(st.ExcludedScopes, nil)
	st.DefaultEntities = mergeEntitySlices(st.DefaultEntities, nil)
	st.AddedEntities = mergeEntitySlices(st.AddedEntities, nil)
	return writeJSONFileAtomic(path, ".mem4j-state-*.tmp", st)
}

func writeJSONFileAtomic(path, tmpPattern string, v any) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := renameWithRetry(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func renameWithRetry(src, dst string) error {
	var err error
	for i, delay := range []time.Duration{0, 5 * time.Millisecond, 15 * time.Millisecond} {
		if i > 0 {
			time.Sleep(delay)
		}
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
	}
	return err
}
