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
		node := change.After
		if node == nil {
			node = change.Before
		}
		name := "새 기억"
		switch {
		case node != nil && node.Key != "":
			name = fmt.Sprintf("%s `%s`", node.Title, node.Key)
		case node != nil:
			name = node.Name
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
			writeDifferences(&b, change.Before, change.After)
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

func writeDifferences(b *strings.Builder, before, after *Snapshot) {
	old, current := before.fields(), after.fields()
	if after == nil {
		b.WriteString("- 삭제한 내용\n")
	}
	for i := range old {
		if after != nil && old[i].text == current[i].text {
			continue
		}
		write := writeLine
		if old[i].isLong {
			if old[i].text != "" && current[i].text != "" {
				writeBlock(b, old[i].name, "diff", diffLines(old[i].text, current[i].text))
				continue
			}
			write = func(b *strings.Builder, name, text string) { writeBlock(b, name, "text", text) }
		}
		if old[i].text != "" {
			write(b, old[i].name+"(변경 전)", old[i].text)
		}
		if current[i].text != "" {
			write(b, current[i].name, current[i].text)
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

// diffLines marks removed lines with "-", added lines with "+", and leaves out
// the lines that stay.
func diffLines(before, after string) string {
	old, current := strings.Split(before, "\n"), strings.Split(after, "\n")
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
	return strings.Join(lines, "\n")
}

type field struct {
	name, text string
	isLong     bool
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
		{name: "종류", text: strings.Join(s.Labels, ", ")},
		{name: "이름", text: s.Name},
		{name: "제목", text: s.Title},
		{name: "시점", text: s.OccurredAt},
		{name: "자동 활성화 금지", text: disabled},
		{name: "연결", text: strings.Join(s.Links, ", ")},
		{name: "설명", text: s.Description, isLong: true},
		{name: "본문", text: s.Body, isLong: true},
	}
}
