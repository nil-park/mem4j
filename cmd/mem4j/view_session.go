package main

import (
	"fmt"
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
	if roots.AgyBrain == "" {
		return resolvedViewSession{}, fmt.Errorf("session %q not found", sessionID)
	}
	logsDir := filepath.Join(roots.AgyBrain, sessionID, ".system_generated", "logs")
	path := filepath.Join(logsDir, "transcript.jsonl")
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return resolvedViewSession{}, fmt.Errorf("session %q not found", sessionID)
	}
	meta := readAgySessionMetadataByID(roots.AgyDB, sessionID)
	if meta.parentID != "" {
		return resolvedViewSession{}, fmt.Errorf("agy session %q is a subagent", sessionID)
	}
	return resolvedViewSession{
		SessionID:          sessionID,
		Harness:            "agy",
		TranscriptPath:     path,
		FullTranscriptPath: filepath.Join(logsDir, "transcript_full.jsonl"),
		CWD:                meta.cwd,
	}, nil
}
