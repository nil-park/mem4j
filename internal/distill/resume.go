package distill

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/nil-park/mem4j/internal/conversation"
)

// Resume finds the item to continue from. runs are the records of the
// conversation from the newest one back to the latest that succeeded. There is
// nothing to distill when firstItem is after the last item.
func Resume(items []conversation.Item, runs []Run) (firstItem int, earlier []Change, err error) {
	firstItem = 1
	if n := len(runs); n > 0 && runs[n-1].Status == StatusOK {
		done := runs[n-1]
		runs = runs[:n-1]
		firstItem = done.Section.LastItem + 1
		if done.Section.LastItem > len(items) {
			err = errRewritten
		} else if hash, hashErr := itemsHash(items[:done.Section.LastItem]); hashErr != nil {
			return 0, nil, hashErr
		} else if hash != done.ItemsHash {
			err = errRewritten
		}
		if err != nil { // Distill the last turn again, because its items changed.
			at := slices.IndexFunc(items, func(item conversation.Item) bool {
				return item.Kind == conversation.KindPrompt && item.ID == done.LastPromptID
			})
			if done.LastPromptID == "" || at < 0 {
				return 0, nil, fmt.Errorf("%w, and its last prompt %q is not in the new one", err, done.LastPromptID)
			}
			firstItem, earlier = at+1, done.Changes()
		}
	}
	return firstItem, append(earlier, UnfinishedChanges(runs)...), nil
}

// UnfinishedChanges returns what the failed runs changed, oldest first.
func UnfinishedChanges(runs []Run) []Change {
	var changes []Change
	for _, run := range slices.Backward(runs) {
		if run.Status != StatusOK {
			changes = append(changes, run.Changes()...)
		}
	}
	return changes
}

var errRewritten = errors.New("the distilled part of the conversation changed")

func itemsHash(items []conversation.Item) (string, error) {
	raw, err := encodeJSON(items)
	if err != nil {
		return "", err
	}
	return textHash(string(raw)), nil
}

func textHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func lastPromptID(items []conversation.Item) string {
	for _, item := range slices.Backward(items) {
		if item.Kind == conversation.KindPrompt {
			return item.ID
		}
	}
	return ""
}
