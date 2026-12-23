package main

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type resolvedViewSession struct {
	SessionID          string
	Harness            string
	TranscriptPath     string
	FullTranscriptPath string
	ProjectDir         string
	HookLogPath        string
	CWD                string
}

func trimTrailingPathSeparators(p string) string {
	for len(p) > 1 {
		last := p[len(p)-1]
		if last != '/' && last != '\\' {
			break
		}
		if len(p) == 3 && p[1] == ':' {
			break
		}
		p = p[:len(p)-1]
	}
	return p
}

func dirBaseName(p string) string {
	p = trimTrailingPathSeparators(p)
	return p[strings.LastIndexAny(p, `/\`)+1:]
}

func validViewSessionID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\:`) && !strings.ContainsRune(id, 0)
}

func findClaudeSessionByID(projectsRoot, sessionID string) (resolvedViewSession, error) {
	if validViewSessionID(sessionID) {
		entries, _ := os.ReadDir(projectsRoot)
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(projectsRoot, e.Name())
			path := filepath.Join(dir, sessionID+".jsonl")
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return resolvedViewSession{SessionID: sessionID, Harness: "claude", TranscriptPath: path, ProjectDir: dir}, nil
			}
		}
	}
	return resolvedViewSession{}, fmt.Errorf("Claude Code session %q not found", sessionID)
}

func findViewSessionByID(roots viewSessionRoots, sessionID string) (resolvedViewSession, error) {
	if !validViewSessionID(sessionID) {
		return resolvedViewSession{}, fmt.Errorf("invalid session ID %q", sessionID)
	}
	if session, err := findClaudeSessionByID(roots.ClaudeProjects, sessionID); err == nil {
		return session, nil
	}
	if session, ok := findAgySessionByID(roots, sessionID); ok {
		return session, nil
	}
	if session, ok := findCodexSessionByID(roots.CodexSessions, sessionID); ok {
		return session, nil
	}
	return resolvedViewSession{}, fmt.Errorf("session %q not found", sessionID)
}

func findAgySessionByID(roots viewSessionRoots, sessionID string) (resolvedViewSession, bool) {
	for _, dir := range roots.AgyDirs {
		if dir == "" {
			continue
		}
		logsDir := filepath.Join(dir, "brain", sessionID, ".system_generated", "logs")
		path := filepath.Join(logsDir, "transcript.jsonl")
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		meta := readAgySessionMetadataByID(roots.AgyDirs, sessionID)
		if meta.parentID != "" {
			return resolvedViewSession{}, false
		}
		return resolvedViewSession{
			SessionID:          sessionID,
			Harness:            "agy",
			TranscriptPath:     path,
			FullTranscriptPath: filepath.Join(logsDir, "transcript_full.jsonl"),
			CWD:                meta.cwd,
		}, true
	}
	return resolvedViewSession{}, false
}

// findCodexSessionByID finds rollout-*-<id>.jsonl and accepts it only when its
// first line is the session_meta of a main session with the same ID.
func findCodexSessionByID(root, sessionID string) (resolvedViewSession, bool) {
	if root == "" {
		return resolvedViewSession{}, false
	}
	suffix := "-" + sessionID + ".jsonl"
	var found resolvedViewSession
	ok := false
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(d.Name(), suffix) {
			return nil
		}
		meta, valid := readCodexSessionMeta(path)
		if !valid || meta.Payload.ID != sessionID || meta.Payload.ParentThreadID != "" {
			return nil
		}
		found = resolvedViewSession{SessionID: sessionID, Harness: "codex", TranscriptPath: path, CWD: strings.TrimSpace(meta.Payload.CWD)}
		ok = true
		return fs.SkipAll
	})
	return found, ok
}

func readCodexSessionMeta(path string) (codexRolloutLine, bool) {
	f, err := os.Open(path)
	if err != nil {
		return codexRolloutLine{}, false
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return codexRolloutLine{}, false
	}
	raw, ok := parseCodexRolloutLine(line)
	return raw, ok && raw.Type == "session_meta"
}
