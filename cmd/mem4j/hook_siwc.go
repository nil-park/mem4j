package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/remote"
)

const sessionStartSIWCCheckTimeout = 3 * time.Second

type siwcCheckOutcome struct {
	ms    int64
	check remote.SignInCheck
	err   error
}

type siwcSessionCheck struct {
	cancel context.CancelFunc
	done   chan siwcCheckOutcome
}

func openServer(serverURL string) (*remote.Client, error) {
	keyPath, err := remote.DefaultAPIKeyPath()
	if err != nil {
		return nil, err
	}
	return remote.NewClient(serverURL, keyPath)
}

func checkSignInOnServer(ctx context.Context, serverURL string) (remote.SignInCheck, error) {
	server, err := openServer(serverURL)
	if err != nil {
		return remote.SignInCheck{}, err
	}
	return server.CheckSignIn(ctx)
}

// startSessionSIWCCheck also wakes a server that has scaled to zero, so the
// first prompt does not wait for it.
func startSessionSIWCCheck(enabled bool, serverURL string, checkFn func(context.Context, string) (remote.SignInCheck, error)) *siwcSessionCheck {
	if !enabled {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionStartSIWCCheckTimeout)
	ch := make(chan siwcCheckOutcome, 1)
	go func() {
		start := time.Now()
		check, err := checkFn(ctx, serverURL)
		ch <- siwcCheckOutcome{ms: time.Since(start).Milliseconds(), check: check, err: err}
	}()
	return &siwcSessionCheck{cancel: cancel, done: ch}
}

func (c *siwcSessionCheck) stop() {
	if c != nil {
		c.cancel()
	}
}

func (c *siwcSessionCheck) finish(entry *hookLogEntry) (warning string, signInRequired bool) {
	if c == nil || c.done == nil {
		return "", false
	}
	res := <-c.done
	c.done = nil
	c.cancel()
	ms := res.ms
	entry.SIWCCheckMs = &ms
	if res.err != nil {
		entry.SIWCCheckError = res.err.Error()
		if errors.Is(res.err, remote.ErrSetup) {
			return formatServerSetupWarning(res.err), false
		}
		return "", false
	}
	entry.SIWCCheckError = res.check.Error
	if res.check.State.NeedsSignIn() {
		return formatSIWCWarning(res.check.State), true
	}
	return "", false
}

func (c *siwcSessionCheck) emit(statePath string, entry *hookLogEntry, stderr io.Writer, writeFn func(warning string) error) error {
	warning, signInRequired := c.finish(entry)
	err := writeFn(warning)
	if err == nil && signInRequired {
		setSIWCAuthWarned(statePath, true, entry, stderr)
	}
	return err
}

func formatServerSetupWarning(err error) string {
	return fmt.Sprintf("mem4j 서버를 사용할 수 없어 상시 지침과 프롬프트에 맞는 기억을 불러오지 못합니다. config.json의 default.serverUrl과 API Key 파일을 확인하세요. (%v)", err)
}

func formatSIWCWarning(state recall.SignInState) string {
	if state == recall.PlanUsageDisabled {
		return "ChatGPT 요금제 사용 권한이 없습니다. 기억은 프롬프트만으로 계속 찾지만 덜 정확하니 mem4j siwc login으로 다시 로그인해 권한을 허용하세요."
	}
	return "ChatGPT에 로그인되어 있지 않습니다. 기억은 프롬프트만으로 계속 찾지만 덜 정확하니 mem4j siwc login을 실행하세요."
}

func pendingSIWCAuthWarning(out recall.Output, prevWarned bool) string {
	if prevWarned || !out.SignIn.NeedsSignIn() {
		return ""
	}
	return formatSIWCWarning(out.SignIn)
}

func setSIWCAuthWarned(statePath string, warned bool, entry *hookLogEntry, stderr io.Writer) {
	if err := updateSessionState(statePath, func(st *sessionState) {
		st.SIWCAuthWarned = warned
	}); err != nil {
		appendEntryError(entry, fmt.Errorf("save siwc warning state: %w", err))
		fmt.Fprintln(stderr, "mem4j hook:", err)
	}
}

func updateSIWCAuthWarned(statePath string, prevWarned bool, authWarn string, out recall.Output, entry *hookLogEntry, stderr io.Writer) {
	if authWarn != "" {
		setSIWCAuthWarned(statePath, true, entry, stderr)
		return
	}
	if prevWarned && out.SignIn == recall.SignedIn {
		setSIWCAuthWarned(statePath, false, entry, stderr)
	}
}
