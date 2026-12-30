package distill

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/nil-park/mem4j/internal/conversation"
)

//go:embed prompts/trial.md
var trialInstructions string

// Trial distills the prompts from first to last and saves no memories. Later
// sections see the changes of earlier ones, and the first failure stops it.
func (d *Distiller) Trial(ctx context.Context, conv Conversation, first, last int) error {
	firstItem, lastItem, err := promptItems(conv.Items, first, last)
	if err != nil {
		return err
	}
	graph := newTrialGraph(d.queryGraph)
	return d.run(ctx, conv, splitItems(conv.Items, firstItem, lastItem, maxSectionBytes), mode{
		name:            "trial",
		instructions:    instructions + "\n" + trialInstructions,
		earlierNote:     "your changes for earlier sections, which lookups do not show",
		changesAreLocal: true,
		change: func(ctx context.Context, arguments json.RawMessage, change *Change, begin func() error) (string, error) {
			trial, err := graph.apply(ctx, change.Tool, arguments)
			if err != nil {
				return "", err
			}
			change.Status, change.Before, change.After = ChangeOK, trial.before, trial.after
			return trial.message + " (trial: recorded, lookups still show the old memories)", begin()
		},
	}, nil)
}

// promptItems returns the item numbers of the prompts from first to last.
func promptItems(items []conversation.Item, first, last int) (firstItem, lastItem int, err error) {
	if len(items) == 0 {
		return 0, 0, fmt.Errorf("the conversation is empty")
	}
	if first < 1 || last < first || last > items[len(items)-1].Prompt {
		return 0, 0, fmt.Errorf("prompts %d to %d are not in the conversation, which has %d", first, last, items[len(items)-1].Prompt)
	}
	// Items before the first prompt belong to it.
	firstItem = 1 + slices.IndexFunc(items, func(item conversation.Item) bool { return max(item.Prompt, 1) >= first })
	lastItem = len(items)
	if after := slices.IndexFunc(items, func(item conversation.Item) bool { return item.Prompt > last }); after >= 0 {
		lastItem = after
	}
	return firstItem, lastItem, nil
}
