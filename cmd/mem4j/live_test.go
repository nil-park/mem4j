package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/recall"
)

func TestLiveCodexSessionStartCachesEntities(t *testing.T) {
	if os.Getenv("MEM4J_LIVE") == "" {
		t.Skip("set MEM4J_LIVE=1 to run against the live server")
	}
	cfg, err := loadHookConfig("")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	live, err := fetchSessionFromServer(ctx, cfg.ServerURL, []string{"test-scope"})
	if err != nil {
		t.Fatal(err)
	}
	want := recall.ResolveEntities(sessionEntityState{}, live.Entities).AllNames
	if len(want) == 0 {
		t.Skip("live graph has no entities")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["test-scope"],"serverUrl":`+mustJSON(t, cfg.ServerURL)+`}}`)
	stateDir := filepath.Join(dir, "state")
	var stdout, stderr bytes.Buffer
	if err := run([]string{"hook", "codex-session-start", "-config", cfgPath, "-state-dir", stateDir, "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(`{"session_id":"test-session","source":"startup"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	st, err := loadSessionState(filepath.Join(stateDir, "test-session.json"))
	if err != nil || !slices.Equal(st.KnownEntities, want) {
		t.Fatalf("known entities count = %d, want %d (err=%v, stderr=%s)", len(st.KnownEntities), len(want), err, stderr.String())
	}
}
