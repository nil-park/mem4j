package distill

import (
	"slices"

	"github.com/nil-park/mem4j/internal/conversation"
)

// maxSectionBytes is about 100,000 tokens, which leaves room for tool results
// below the 272,000 tokens where the API charges more.
const maxSectionBytes = 300_000

// Section is a range of items to distill. Item numbers start at 1 and both
// ends are included.
type Section struct {
	FirstItem   int `json:"firstItem"`
	LastItem    int `json:"lastItem"`
	FirstPrompt int `json:"firstPrompt"`
	LastPrompt  int `json:"lastPrompt"`
}

// splitItems divides the items from first to last into sections of at most
// maxBytes of model input. It only cuts between prompts, so a larger prompt
// gets a section of its own.
func splitItems(items []conversation.Item, first, last, maxBytes int) []Section {
	var sections []Section
	size := 0
	for i := first - 1; i < last; {
		prompt, start, turnSize := items[i].Prompt, i, 0
		for ; i < last && items[i].Prompt == prompt; i++ {
			turnSize += len(renderItem(i+1, items[i], maxToolRunes))
		}
		prompt = max(prompt, 1) // Items before the first prompt belong to it.
		if n := len(sections); n > 0 && (sections[n-1].LastPrompt == prompt || size+turnSize <= maxBytes) {
			sections[n-1].LastItem, sections[n-1].LastPrompt = i, prompt
			size += turnSize
			continue
		}
		sections = append(sections, Section{FirstItem: start + 1, LastItem: i, FirstPrompt: prompt, LastPrompt: prompt})
		size = turnSize
	}
	return sections
}

// evidencePrompts returns the prompts that a change in the section can cite.
// It includes the prompt whose answer starts the section.
func (s Section) evidencePrompts(items []conversation.Item) []int {
	var prompts []int
	for _, item := range items[s.FirstItem-1 : s.LastItem] {
		if item.Prompt > 0 && !slices.Contains(prompts, item.Prompt) {
			prompts = append(prompts, item.Prompt)
		}
	}
	return prompts
}
