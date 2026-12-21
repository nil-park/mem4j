package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type agySessionMetadata struct {
	cwd      string
	parentID string
}

func agyWorkspacePath(value string) string {
	var uris []string
	if json.Unmarshal([]byte(value), &uris) != nil {
		return ""
	}
	for _, raw := range uris {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "file" {
			continue
		}
		path := u.Path
		if u.Host != "" && u.Host != "localhost" {
			return "//" + u.Host + path
		}
		if len(path) >= 3 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
		return path
	}
	return ""
}

func openAgySQLiteReadOnly(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(absolute)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	dsn := url.URL{Scheme: "file", Path: uriPath, RawQuery: "mode=ro&_pragma=busy_timeout%28500%29"}
	return sql.Open("sqlite", dsn.String())
}

func readAgySessionMetadata(path string) map[string]agySessionMetadata {
	result := make(map[string]agySessionMetadata)
	db, err := openAgySQLiteReadOnly(path)
	if err != nil {
		return result
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, `SELECT conversation_id, workspace_uris, parent_conversation_id FROM conversation_summaries ORDER BY last_modified_time DESC LIMIT 500`)
	if err != nil {
		return result
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var workspace, parent sql.NullString
		if rows.Scan(&id, &workspace, &parent) == nil {
			result[id] = agySessionMetadata{cwd: agyWorkspacePath(workspace.String), parentID: parent.String}
		}
	}
	return result
}

func readAgySessionMetadataByID(path, conversationID string) agySessionMetadata {
	db, err := openAgySQLiteReadOnly(path)
	if err != nil {
		return agySessionMetadata{}
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var workspace, parent sql.NullString
	row := db.QueryRowContext(ctx, `SELECT workspace_uris, parent_conversation_id FROM conversation_summaries WHERE conversation_id = ? LIMIT 1`, conversationID)
	if row.Scan(&workspace, &parent) != nil {
		return agySessionMetadata{}
	}
	return agySessionMetadata{cwd: agyWorkspacePath(workspace.String), parentID: parent.String}
}

func scanAgySessions(roots viewSessionRoots, add func(viewSessionEntry)) {
	metadata := readAgySessionMetadata(roots.AgyDB)
	dirs, _ := os.ReadDir(roots.AgyBrain)
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		id := dir.Name()
		meta := metadata[id]
		if meta.parentID != "" {
			continue
		}
		entry := viewSessionEntry{Harness: "agy", SessionID: id, CWD: meta.cwd, Clickable: true}
		path := filepath.Join(roots.AgyBrain, id, ".system_generated", "logs", "transcript.jsonl")
		scanJSONLLines(path, func(line []byte) {
			var raw struct {
				Type      string `json:"type"`
				CreatedAt string `json:"created_at"`
				Model     string `json:"model"`
				Source    string `json:"source"`
			}
			if json.Unmarshal(line, &raw) != nil {
				return
			}
			entry.noteTime(raw.CreatedAt)
			if raw.Type == "PLANNER_RESPONSE" && raw.Model != "" {
				entry.Model = raw.Model
			}
			if raw.Type == "USER_INPUT" && raw.Source == "USER_EXPLICIT" {
				entry.PromptCount++
			}
		})
		add(entry)
	}
}
