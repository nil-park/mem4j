package main

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/claudecli"
)

func TestLiveQueryBackendLatency(t *testing.T) {
	if os.Getenv("MEM4J_LIVE") == "" {
		t.Skip("set MEM4J_LIVE=1 to run live query backend latency comparison")
	}
	origTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t.Fatalf("http.DefaultTransport is %T, want *http.Transport", http.DefaultTransport)
	}
	t.Cleanup(func() { http.DefaultTransport = origTransport })

	in := claudecli.QueryInput{
		Entities: []string{
			"repo-alpha", "repo-beta", "repo-gamma", "android-reader", "web-editor",
			"cloud-api", "auth-proxy", "billing-worker", "search-indexer", "deploy-bot",
			"metrics-collector", "cache-layer", "queue-runner", "design-system", "mobile-sync",
			"desktop-client", "cli-tool", "docs-site", "config-service", "audit-logger",
			"media-transcoder", "export-service", "notify-gateway", "scheduler-job", "backup-daemon",
			"feature-flags", "search-ui", "admin-console", "user-profile", "token-vault",
		},
		DefaultEntities: []string{"cli-tool"},
		ActiveScopes:    []string{"repo-alpha", "github-repo"},
		WorkingDir:      "c:/work/repo-alpha",
		Turns: []claudecli.QueryTurn{
			{User: "최근 배포 실패 원인을 찾아봤어?", Assistant: "deploy-bot 로그를 확인했고 cloud-api 타임아웃이 원인이었습니다."},
			{User: "재시도 정책은 어디에 정리돼 있지?", Assistant: "docs-site의 운영 문서와 config-service 기본값에 기록돼 있습니다."},
			{User: "그럼 모바일 쪽 편집 기능도 살펴보자.", Assistant: "네, android-reader와 web-editor에서 관련 설정을 확인하겠습니다."},
		},
		Prompt: "android-reader에서 토픽 제목을 바꾸고 오프라인에서 내보낼 수 있는지 알려줘.",
	}

	type runner struct {
		name string
		fn   func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error)
	}
	runners := []runner{
		{"siwc", claudecli.RunSIWCQuery},
		{"codex", claudecli.RunCodexQuery},
		{"claude", claudecli.RunQuery},
		{"agy", claudecli.RunAgyQuery},
	}

	for i := 1; i <= 5; i++ {
		for _, r := range runners {
			var tr *http.Transport
			if r.name == "siwc" {
				// Use a fresh Transport per SIWC call so TCP and TLS handshakes
				// match a newly started hook process.
				tr = origTransport.Clone()
				http.DefaultTransport = tr
			}
			start := time.Now()
			res, metrics, cleanup, err := r.fn(context.Background(), in)
			elapsed := time.Since(start).Round(time.Millisecond)
			cleanup()
			if tr != nil {
				tr.CloseIdleConnections()
			}
			u := metrics.Tokens
			if err != nil {
				t.Errorf("run %d [%s]: elapsed=%s err=%v", i, r.name, elapsed, err)
				continue
			}
			t.Logf("run %d [%s]: elapsed=%s tokens(in=%d cache_read=%d cache_write=%d out=%d) entities=%v queries=%v",
				i, r.name, elapsed, u.InputTokens, u.CacheReadInputTokens, u.CacheCreation5m(), u.OutputTokens, res.Entities, res.Queries)
		}
	}
}
