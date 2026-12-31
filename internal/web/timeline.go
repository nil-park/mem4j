package web

import (
	"slices"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
)

// timelineEntry holds a prompt with everything up to the next one, a recall
// without a prompt in the conversation, or a distillation run.
type timelineEntry struct {
	Prompt *promptView `json:"prompt,omitempty"`
	Recall *recall     `json:"recall,omitempty"`
	Run    *runView    `json:"run,omitempty"`
}

type promptView struct {
	Number  int        `json:"number"` // 0 for what comes before the first prompt
	Time    string     `json:"time,omitempty"`
	Text    string     `json:"text"`
	Items   []itemView `json:"items"`
	Recalls []*recall  `json:"recalls"`
}

// buildTimeline returns the latest entry first.
func buildTimeline(items []conversation.Item, recalls []*recall, runs []runView) []timelineEntry {
	byPrompt := map[string][]*recall{}
	var others []*recall
	for _, r := range recalls {
		if r.InConversation {
			byPrompt[r.Inject.PromptID] = append(byPrompt[r.Inject.PromptID], r)
		} else {
			others = append(others, r)
		}
	}

	// Prompts that the harness joined into one entry share an ID, so each takes
	// one recall and the last takes the rest.
	left := map[string]int{}
	for _, item := range items {
		if item.Kind == conversation.KindPrompt {
			left[item.ID]++
		}
	}

	var prompts []*promptView
	var times []time.Time // of the prompts
	for start := 0; start < len(items); {
		end := start + 1
		for end < len(items) && items[end].Prompt == items[start].Prompt {
			end++
		}
		view := &promptView{Number: items[start].Prompt, Time: items[start].Time, Recalls: []*recall{}}
		rest := start
		if items[start].Kind == conversation.KindPrompt {
			view.Text = items[start].Text
			id := items[start].ID
			waiting := byPrompt[id]
			taken := len(waiting)
			if left[id]--; left[id] > 0 {
				taken = min(taken, 1)
			}
			view.Recalls = append(view.Recalls, waiting[:taken]...)
			byPrompt[id] = waiting[taken:]
			rest++
		}
		view.Items = viewItems(items[rest:end], rest)
		at, _ := time.Parse(time.RFC3339Nano, view.Time) // Without a time, it does not separate the others.
		prompts, times = append(prompts, view), append(times, at)
		start = end
	}

	// after[i] follows prompt i-1.
	type placed struct {
		at    time.Time
		entry timelineEntry
	}
	after := make([][]placed, len(prompts)+1)
	for _, r := range others {
		i := len(prompts)
		for i > 0 && (times[i-1].IsZero() || times[i-1].After(r.Time)) {
			i--
		}
		after[i] = append(after[i], placed{r.Time, timelineEntry{Recall: r}})
	}
	for _, run := range runs {
		i := len(prompts)
		for i > 0 && prompts[i-1].Number > run.Section.LastPrompt {
			i--
		}
		after[i] = append(after[i], placed{run.StartedAt, timelineEntry{Run: &run}})
	}

	timeline := []timelineEntry{}
	for i, entries := range after {
		if i > 0 {
			timeline = append(timeline, timelineEntry{Prompt: prompts[i-1]})
		}
		slices.SortStableFunc(entries, func(a, b placed) int { return a.at.Compare(b.at) })
		for _, p := range entries {
			timeline = append(timeline, p.entry)
		}
	}
	slices.Reverse(timeline)
	return timeline
}
