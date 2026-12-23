package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/nil-park/mem4j/internal/siwc"
)

// sessionStartSIWCCheckTimeout caps lock waiting so that worst-case wait plus
// an uncancelled refresh (10s) stays below Codex's 15s SessionStart limit.
const sessionStartSIWCCheckTimeout = 3 * time.Second

type siwcCheckOutcome struct {
	ms  int64
	err error
}

type siwcSessionCheck struct {
	cancel context.CancelFunc
	done   chan siwcCheckOutcome
}

func defaultCheckSIWC(ctx context.Context) error {
	path, err := siwc.DefaultCredentialsPath()
	if err != nil {
		return err
	}
	_, err = siwc.NewClient(path).EnsureAccessToken(ctx)
	return err
}

func startSessionSIWCCheck(enabled bool, checkFn func(context.Context) error) *siwcSessionCheck {
	if !enabled {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionStartSIWCCheckTimeout)
	ch := make(chan siwcCheckOutcome, 1)
	go func() {
		start := time.Now()
		err := checkFn(ctx)
		ch <- siwcCheckOutcome{ms: time.Since(start).Milliseconds(), err: err}
	}()
	return &siwcSessionCheck{cancel: cancel, done: ch}
}

func (c *siwcSessionCheck) stop() {
	if c != nil {
		c.cancel()
	}
}

func (c *siwcSessionCheck) finish(entry *hookLogEntry) string {
	if c == nil || c.done == nil {
		return ""
	}
	res := <-c.done
	c.done = nil
	c.cancel()
	ms := res.ms
	entry.SIWCCheckMs = &ms
	if res.err != nil {
		entry.SIWCCheckError = res.err.Error()
		if siwc.NeedsSignIn(res.err) {
			return formatSIWCWarning(res.err)
		}
	}
	return ""
}

func (c *siwcSessionCheck) emit(statePath string, entry *hookLogEntry, stderr io.Writer, writeFn func(authWarn string) error) error {
	authWarn := c.finish(entry)
	err := writeFn(authWarn)
	if err == nil && authWarn != "" {
		setSIWCAuthWarned(statePath, true, entry, stderr)
	}
	return err
}

func formatSIWCWarning(err error) string {
	if errors.Is(err, siwc.ErrPlanUsageDisabled) {
		return "ChatGPT 요금제 사용 권한이 없습니다. 기억은 프롬프트만으로 계속 찾지만 덜 정확하니 mem4j siwc login으로 다시 로그인해 권한을 허용하세요."
	}
	return "ChatGPT에 로그인되어 있지 않습니다. 기억은 프롬프트만으로 계속 찾지만 덜 정확하니 mem4j siwc login을 실행하세요."
}

func pendingSIWCAuthWarning(out promptRecallOutput, prevWarned bool) string {
	if out.QueryBackend != queryBackendSIWC || prevWarned || !siwc.NeedsSignIn(out.QueryErr) {
		return ""
	}
	return formatSIWCWarning(out.QueryErr)
}

func setSIWCAuthWarned(statePath string, warned bool, entry *hookLogEntry, stderr io.Writer) {
	if err := updateSessionState(statePath, func(st *sessionState) {
		st.SIWCAuthWarned = warned
	}); err != nil {
		appendEntryError(entry, fmt.Errorf("save siwc warning state: %w", err))
		fmt.Fprintln(stderr, "mem4j hook:", err)
	}
}

func updateSIWCAuthWarned(statePath string, prevWarned bool, authWarn string, out promptRecallOutput, entry *hookLogEntry, stderr io.Writer) {
	if authWarn != "" {
		setSIWCAuthWarned(statePath, true, entry, stderr)
		return
	}
	if prevWarned && out.QueryBackend == queryBackendSIWC && out.QueryErr == nil {
		setSIWCAuthWarned(statePath, false, entry, stderr)
	}
}
