package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/memtext"
)

// claudeSessionSoftLimit leaves margin below Claude Code's 10,000-character
// additionalContext truncation limit.
const claudeSessionSoftLimit = 9000

const (
	mem4jSessionContextHeader = "다음은 사용자 공유 기억 저장소(mem4j)에서 현재 세션의 활성 스코프 기준으로 조회한 정보이다."
	mem4jPromptContextHeader  = "다음은 사용자 공유 기억 저장소(mem4j)에서 현재 프롬프트와 관련해 조회한 기억이다."
)

type hookSpecificContext struct {
	HookEventName     string `json:"hookEventName"`
	AdditionalContext string `json:"additionalContext"`
}

type hookContextOutput struct {
	SystemMessage      string               `json:"systemMessage,omitempty"`
	HookSpecificOutput *hookSpecificContext `json:"hookSpecificOutput,omitempty"`
}

type agySystemMessageInner struct {
	SystemMessage string `json:"systemMessage"`
}

type agyInjectStep struct {
	SystemMessage *agySystemMessageInner `json:"systemMessage,omitempty"`
}

type agyInjectOutput struct {
	InjectSteps []agyInjectStep `json:"injectSteps"`
}

func formatSessionContext(activeScopes []string, statePath string, insts []graph.Instruction, allScopes []graph.Scope, entityCtx sessionEntityContext, maxRunes int) (text string, omittedInstructions bool) {
	if len(insts) == 0 && len(allScopes) == 0 && !entityCtx.Enabled {
		return "", false
	}
	full := buildSessionContext(activeScopes, statePath, insts, allScopes, entityCtx, false)
	if maxRunes <= 0 || utf8.RuneCountInString(full) <= maxRunes {
		return full, false
	}
	if len(insts) > 0 {
		return buildSessionContext(activeScopes, statePath, nil, allScopes, entityCtx, true), true
	}
	return full, false
}

func buildSessionContext(activeScopes []string, statePath string, insts []graph.Instruction, allScopes []graph.Scope, entityCtx sessionEntityContext, omittedInstructions bool) string {
	var b strings.Builder
	b.WriteString(mem4jSessionContextHeader + "\n")
	fmt.Fprintf(&b, "활성 스코프: %s\n", strings.Join(activeScopes, ", "))
	if statePath != "" {
		fmt.Fprintf(&b, "세션 상태 파일: %s\n", filepath.ToSlash(statePath))
	}
	if omittedInstructions {
		if statePath != "" {
			fmt.Fprintf(&b, "\n적용 중인 상시 지침이 컨텍스트 길이 제한을 넘어 생략되었다. `mem4j instruction recall -state %q`로 능동 조회한다.\n", filepath.ToSlash(statePath))
		} else {
			fmt.Fprintf(&b, "\n적용 중인 상시 지침이 컨텍스트 길이 제한을 넘어 생략되었다. `mem4j instruction recall %s`로 능동 조회한다.\n", formatScopeFlags(activeScopes))
		}
	} else if len(insts) > 0 {
		b.WriteString("\n### 적용 중인 상시 지침\n\n")
		memtext.WriteMerged(&b, insts)
	}
	if len(allScopes) > 0 {
		b.WriteString("\n### 등록된 전체 스코프 목록\n\n")
		memtext.WriteScopes(&b, allScopes)
	}
	if sec := formatSessionEntitySection(entityCtx); sec != "" {
		out := strings.TrimRight(b.String(), "\n")
		return out + "\n\n" + sec
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatScopeFlags(scopes []string) string {
	parts := make([]string, 0, len(scopes))
	for _, s := range scopes {
		parts = append(parts, fmt.Sprintf("-scope %q", s))
	}
	return strings.Join(parts, " ")
}

func formatPromptContext(activeScopes []string, reminders []graph.Reminder, statements []graph.Statement, events []graph.Event) string {
	header := mem4jPromptContextHeader + "\n" +
		"현재 프롬프트만 비교해 조회했으므로 현재 작업과 무관한 항목이 포함될 수 있다.\n"
	return formatPromptBody(header, activeScopes, reminders, statements, events)
}

func formatPromptBody(header string, activeScopes []string, reminders []graph.Reminder, statements []graph.Statement, events []graph.Event) string {
	if len(reminders) == 0 && len(statements) == 0 && len(events) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(header)
	if len(activeScopes) > 0 {
		fmt.Fprintf(&b, "활성 스코프: %s\n", strings.Join(activeScopes, ", "))
	}
	if len(reminders) > 0 {
		b.WriteString("\n### 조건부 리마인더\n\n")
		memtext.WriteReminders(&b, reminders, memtext.Extras{Score: true})
	}
	if len(statements) > 0 {
		b.WriteString("\n### 관련 사실\n\n")
		memtext.WriteStatements(&b, statements, memtext.Extras{Score: true})
	}
	if len(events) > 0 {
		b.WriteString("\n### 관련 이력\n\n")
		memtext.WriteEvents(&b, events, memtext.Extras{Score: true})
	}
	return strings.TrimRight(b.String(), "\n")
}

func recordPromptMatches(entry *hookLogEntry, reminders []graph.Reminder, statements []graph.Statement, events []graph.Event) {
	for _, r := range reminders {
		entry.MatchedKeys = append(entry.MatchedKeys, "reminder:"+r.Key)
		if r.Score > entry.TopScore {
			entry.TopScore = r.Score
		}
	}
	for _, s := range statements {
		entry.MatchedKeys = append(entry.MatchedKeys, "statement:"+s.Key)
		if s.Score > entry.TopScore {
			entry.TopScore = s.Score
		}
	}
	for _, e := range events {
		entry.MatchedKeys = append(entry.MatchedKeys, "event:"+e.Key)
		if e.Score > entry.TopScore {
			entry.TopScore = e.Score
		}
	}
}

func writeJSONLine(w io.Writer, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

func writeHookSessionOutput(w io.Writer, additionalContext, systemMessage string) error {
	return writeHookEventOutput(w, "SessionStart", additionalContext, systemMessage)
}

func writeHookEventOutput(w io.Writer, eventName, additionalContext, systemMessage string) error {
	if additionalContext == "" && systemMessage == "" {
		return nil
	}
	out := hookContextOutput{SystemMessage: systemMessage}
	if additionalContext != "" {
		out.HookSpecificOutput = &hookSpecificContext{
			HookEventName:     eventName,
			AdditionalContext: additionalContext,
		}
	}
	return writeJSONLine(w, out)
}

func writeAgyEmptyOutput(w io.Writer) {
	_, _ = io.WriteString(w, "{}\n")
}

func writeAgySessionOutput(w io.Writer, msg string) error {
	if msg == "" {
		writeAgyEmptyOutput(w)
		return nil
	}
	return writeJSONLine(w, agyInjectOutput{
		InjectSteps: []agyInjectStep{
			{SystemMessage: &agySystemMessageInner{SystemMessage: msg}},
		},
	})
}

func writeAgyStepsOutput(w io.Writer, sessionMsg, promptMsg string) error {
	steps := make([]agyInjectStep, 0, 2)
	if sessionMsg != "" {
		steps = append(steps, agyInjectStep{
			SystemMessage: &agySystemMessageInner{SystemMessage: sessionMsg},
		})
	}
	if promptMsg != "" {
		steps = append(steps, agyInjectStep{
			SystemMessage: &agySystemMessageInner{SystemMessage: promptMsg},
		})
	}
	if len(steps) == 0 {
		writeAgyEmptyOutput(w)
		return nil
	}
	return writeJSONLine(w, agyInjectOutput{InjectSteps: steps})
}
