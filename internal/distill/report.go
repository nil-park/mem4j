package distill

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
)

const maxPromptExcerptRunes = 60

// Markdown is the report for the user: what the model says it did, followed by
// what the record shows it did.
func (r Run) Markdown(items []conversation.Item) string {
	if r.Model == "" {
		return r.markdownWithoutModel()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# 정제 보고: 프롬프트 %d~%d\n\n", r.Section.FirstPrompt, r.Section.LastPrompt)
	if r.Mode == "trial" {
		b.WriteString("시험 모드로 실행했으므로 아래 변경은 실제 기억에 반영되지 않았다.\n\n")
	}
	if r.Error != "" {
		fmt.Fprintf(&b, "- 결과: 실패. %s\n", r.Error)
	} else {
		b.WriteString("- 결과: 성공\n")
	}
	fmt.Fprintf(&b, "- 세션: %s `%s`\n- 처리한 항목: %d~%d\n", r.Harness, r.SessionID, r.Section.FirstItem, r.Section.LastItem)
	if r.FinishedAt != nil {
		fmt.Fprintf(&b, "- 걸린 시간: %s\n", r.FinishedAt.Sub(r.StartedAt).Round(time.Second))
	}
	var input, cached int
	for _, call := range r.ModelCalls {
		input += call.Tokens.Input + call.Tokens.CacheRead + call.Tokens.CacheWrite
		cached += call.Tokens.CacheRead
	}
	fmt.Fprintf(&b, "- 모델: `%s`(추론 강도 `%s`), 호출 %d번, 도구 호출 %d번\n", r.Model, r.Effort, len(r.ModelCalls), len(r.ToolCalls))
	fmt.Fprintf(&b, "- 입력 토큰: %d(캐시에서 읽은 토큰 %d)\n- API 단가로 추산한 비용: $%.3f\n", input, cached, r.CostUSD)
	if r.Report != "" {
		fmt.Fprintf(&b, "\n## 모델의 보고\n\n%s\n", r.Report)
	}

	changes := r.Changes()
	fmt.Fprintf(&b, "\n## 실제 변경 %d건\n", len(changes))
	for i, change := range changes {
		name, key := change.Memory()
		switch {
		case key != "":
			name = fmt.Sprintf("%s `%s`", name, key)
		case name == "":
			name = "새 기억"
		}
		fmt.Fprintf(&b, "\n### %d. `%s`: %s\n\n- 이유: %s\n", i+1, change.Tool, name, change.Reason)
		for _, prompt := range change.EvidencePrompts {
			fmt.Fprintf(&b, "- 근거: 프롬프트 %d \"%s\"\n", prompt, promptExcerpt(items, prompt))
		}
		switch {
		case change.Status == ChangePending || change.Status == ChangeUnconfirmed:
			b.WriteString("- **확인 필요**: 저장됐는지 알 수 없으므로 직접 조회해 확인해야 한다.\n")
		case change.AfterError != "":
			fmt.Fprintf(&b, "- 저장했지만 변경 후 내용을 조회하지 못했다: %s\n", change.AfterError)
		default:
			writeDifferences(&b, change)
		}
	}
	return b.String()
}

func (r Run) markdownWithoutModel() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 정제 보고: 모델을 호출하지 않음\n\n- 세션: %s `%s`\n", r.Harness, r.SessionID)
	if r.Error != "" {
		fmt.Fprintf(&b, "- 결과: 실패. %s\n", r.Error)
	} else {
		fmt.Fprintf(&b, "- 이유: %s\n- 다음 정제를 시작할 항목: %d\n", r.Note, r.Section.LastItem+1)
	}
	return b.String()
}

func promptExcerpt(items []conversation.Item, prompt int) string {
	i := slices.IndexFunc(items, func(item conversation.Item) bool {
		return item.Prompt == prompt && item.Kind == conversation.KindPrompt
	})
	if i < 0 {
		return ""
	}
	excerpt, omitted := cutRunes(strings.Join(strings.Fields(items[i].Text), " "), maxPromptExcerptRunes)
	if omitted > 0 {
		excerpt += "…"
	}
	return excerpt
}

// Memory returns the title and key of a memory, or only the name of a scope or
// an entity. Both are empty when it is unknown what a change created.
func (c Change) Memory() (name, key string) {
	node := c.After
	if node == nil {
		node = c.Before
	}
	switch {
	case node == nil:
		return "", ""
	case node.Key != "":
		return node.Title, node.Key
	default:
		return node.Name, ""
	}
}

// FieldChange is a field with different text before and after a change.
type FieldChange struct {
	Name   string // as in the web viewer
	label  string // as in the report
	Before string
	After  string
	isLong bool
}

// Fields returns every field of a new or deleted memory that has text.
func (c Change) Fields() []FieldChange {
	old, current := c.Before.fields(), c.After.fields()
	var changed []FieldChange
	for i := range old {
		if old[i].text != current[i].text {
			changed = append(changed, FieldChange{old[i].name, old[i].label, old[i].text, current[i].text, old[i].isLong})
		}
	}
	return changed
}

func writeDifferences(b *strings.Builder, change Change) {
	if change.After == nil {
		b.WriteString("- 삭제한 내용\n")
	}
	for _, field := range change.Fields() {
		write := writeLine
		if field.isLong {
			if field.Before != "" && field.After != "" {
				writeBlock(b, field.label, "diff", strings.Join(field.DiffLines(), "\n"))
				continue
			}
			write = func(b *strings.Builder, name, text string) { writeBlock(b, name, "text", text) }
		}
		if field.Before != "" {
			write(b, field.label+"(변경 전)", field.Before)
		}
		if field.After != "" {
			write(b, field.label, field.After)
		}
	}
}

func writeLine(b *strings.Builder, name, text string) { fmt.Fprintf(b, "- %s: %s\n", name, text) }

// writeBlock uses a fence that is longer than any run of tildes in the text.
func writeBlock(b *strings.Builder, name, language, text string) {
	fence := "~~~"
	for strings.Contains(text, fence) {
		fence += "~"
	}
	fmt.Fprintf(b, "\n%s\n\n%s%s\n%s\n%s\n", name, fence, language, strings.TrimRight(text, "\n"), fence)
}

// DiffLines marks removed lines with "-", added lines with "+", and leaves out
// the lines that stay.
func (f FieldChange) DiffLines() []string {
	old, current := splitLines(f.Before), splitLines(f.After)
	// common[i][j] is the most lines that old[i:] and current[j:] can share.
	common := make([][]int, len(old)+1)
	for i := range common {
		common[i] = make([]int, len(current)+1)
	}
	for i := len(old) - 1; i >= 0; i-- {
		for j := len(current) - 1; j >= 0; j-- {
			if old[i] == current[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var lines []string
	for i, j := 0, 0; i < len(old) || j < len(current); {
		switch {
		case i < len(old) && j < len(current) && old[i] == current[j]:
			i++
			j++
		case j == len(current) || i < len(old) && common[i+1][j] >= common[i][j+1]:
			lines = append(lines, "-"+old[i])
			i++
		default:
			lines = append(lines, "+"+current[j])
			j++
		}
	}
	return lines
}

// splitLines returns no line for a missing field.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

type field struct {
	name, label, text string
	isLong            bool
}

// fields lists the same fields for every snapshot, including a missing one.
func (s *Snapshot) fields() []field {
	if s == nil {
		s = &Snapshot{}
	}
	disabled := ""
	if s.DisableModelInvocation {
		disabled = "true"
	}
	return []field{
		{name: "Kind", label: "종류", text: strings.Join(s.Labels, ", ")},
		{name: "Name", label: "이름", text: s.Name},
		{name: "Title", label: "제목", text: s.Title},
		{name: "Time", label: "시점", text: s.OccurredAt},
		{name: "Auto-activation off", label: "자동 활성화 금지", text: disabled},
		{name: "Links", label: "연결", text: strings.Join(s.Links, ", ")},
		{name: "Description", label: "설명", text: s.Description, isLong: true},
		{name: "Body", label: "본문", text: s.Body, isLong: true},
	}
}
