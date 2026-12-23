package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const maxViewSessions = 20

type viewSessionEntry struct {
	Harness     string    `json:"harness"`
	SessionID   string    `json:"sessionId"`
	DirName     string    `json:"dirName"`
	CWD         string    `json:"cwd,omitempty"`
	Model       string    `json:"model"`
	StartedAt   time.Time `json:"startedAt"`
	LastAt      time.Time `json:"lastAt"`
	PromptCount int       `json:"promptCount"`
	Clickable   bool      `json:"clickable"`
}

type viewSessionRoots struct {
	ClaudeProjects string
	AgyDirs        []string
	CodexSessions  string
}

func defaultViewSessionRoots() (viewSessionRoots, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return viewSessionRoots{}, fmt.Errorf("resolve home directory: %w", err)
	}
	gemini := filepath.Join(home, ".gemini")
	return viewSessionRoots{
		ClaudeProjects: filepath.Join(home, ".claude", "projects"),
		AgyDirs: []string{
			filepath.Join(gemini, "antigravity"),
			filepath.Join(gemini, "antigravity-cli"),
			filepath.Join(gemini, "antigravity-ide"),
		},
		CodexSessions: filepath.Join(home, ".codex", "sessions"),
	}, nil
}

func (e *viewSessionEntry) noteTime(value string) {
	ts, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return
	}
	ts = ts.UTC()
	if e.StartedAt.IsZero() || ts.Before(e.StartedAt) {
		e.StartedAt = ts
	}
	if ts.After(e.LastAt) {
		e.LastAt = ts
	}
}

func scanJSONLLines(path string, visit func([]byte)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			visit(line)
		}
		if err != nil {
			return
		}
	}
}

func scanViewSessions(roots viewSessionRoots) []viewSessionEntry {
	sessions := make([]viewSessionEntry, 0)
	add := func(entry viewSessionEntry) {
		if !entry.LastAt.IsZero() && entry.SessionID != "" {
			entry.DirName = dirBaseName(entry.CWD)
			sessions = append(sessions, entry)
		}
	}
	scanClaudeSessions(roots.ClaudeProjects, add)
	scanAgySessions(roots, add)
	scanCodexSessions(roots.CodexSessions, add)
	sort.Slice(sessions, func(i, j int) bool {
		a, b := sessions[i], sessions[j]
		if !a.LastAt.Equal(b.LastAt) {
			return a.LastAt.After(b.LastAt)
		}
		if a.Harness != b.Harness {
			return a.Harness < b.Harness
		}
		return a.SessionID < b.SessionID
	})
	if len(sessions) > maxViewSessions {
		sessions = sessions[:maxViewSessions]
	}
	return sessions
}

func scanClaudeSessions(root string, add func(viewSessionEntry)) {
	dirs, _ := os.ReadDir(root)
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		project := filepath.Join(root, dir.Name())
		files, _ := os.ReadDir(project)
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".jsonl") {
				continue
			}
			id := strings.TrimSuffix(file.Name(), ".jsonl")
			if validViewSessionID(id) {
				add(scanClaudeSession(filepath.Join(project, file.Name()), id))
			}
		}
	}
}

func scanClaudeSession(path, id string) viewSessionEntry {
	entry := viewSessionEntry{Harness: "claude", SessionID: id, Clickable: true}
	scanJSONLLines(path, func(line []byte) {
		var raw struct {
			Type             string          `json:"type"`
			Operation        string          `json:"operation"`
			Timestamp        string          `json:"timestamp"`
			CWD              string          `json:"cwd"`
			IsSidechain      bool            `json:"isSidechain"`
			IsMeta           bool            `json:"isMeta"`
			IsCompactSummary bool            `json:"isCompactSummary"`
			Content          json.RawMessage `json:"content"`
			Message          *struct {
				Model   string          `json:"model"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &raw) != nil {
			return
		}
		entry.noteTime(raw.Timestamp)
		if entry.CWD == "" {
			entry.CWD = strings.TrimSpace(raw.CWD)
		}
		prompt := transcriptPromptEntry{
			Type: raw.Type, Operation: raw.Operation, IsSidechain: raw.IsSidechain,
			IsMeta: raw.IsMeta, IsCompactSummary: raw.IsCompactSummary, Content: raw.Content,
			HasMessage: raw.Message != nil,
		}
		if raw.Message != nil {
			prompt.MessageContent = raw.Message.Content
			if raw.Type == "assistant" && !raw.IsSidechain && strings.TrimSpace(raw.Message.Model) != "" {
				entry.Model = strings.TrimSpace(raw.Message.Model)
			}
		}
		if _, _, ok := classifyTranscriptPrompt(prompt); ok {
			entry.PromptCount++
		}
	})
	return entry
}
