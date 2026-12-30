package main

import (
	"path"
	"slices"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
)

// maxFailures in a row stop the automatic distillation of a conversation.
const maxFailures = 3

// Metadata of run.json, so that listing the records is enough to find the
// conversations to distill.
const (
	statusMetaKey     = "status"
	generationMetaKey = "generation" // of the conversation
	completeMetaKey   = "complete"   // "true" when the section reaches the end of the conversation
)

type session struct {
	harness conversation.Harness
	id      string
}

// progress is how far one conversation is distilled.
type progress struct {
	session
	updated   time.Time
	succeeded bool // at least once
	failures  int  // since the last success
	upToDate  bool // the last success covers the whole conversation
}

func (p progress) isStopped() bool { return p.failures >= maxFailures }

// isDue must not be used while a distill job runs, because its record would
// count as a failure.
func (p progress) isDue() bool { return !p.isStopped() && (p.failures > 0 || !p.upToDate) }

// listProgress returns the conversation that has waited longest first. Both
// arguments are in ascending order of their names.
func listProgress(conversations, records []gcs.Object) []progress {
	runs := map[string][]gcs.Object{}
	for _, record := range records {
		if path.Base(record.Name) == recordFile {
			dir := path.Dir(path.Dir(record.Name))
			runs[dir] = append(runs[dir], record)
		}
	}
	var all []progress
	for _, saved := range conversations {
		harness, id, ok := conversation.ParseObjectName(saved.Name)
		if !ok {
			continue
		}
		p := progress{session: session{harness, id}, updated: saved.Updated}
		for _, run := range runs[recordPrefix+distill.SessionDir(harness, id)] {
			status, known := run.Metadata[statusMetaKey]
			// The only record without metadata is a success from before it existed.
			if known && status != string(distill.StatusOK) {
				p.failures++
				continue
			}
			p.succeeded, p.failures = true, 0
			p.upToDate = run.Metadata[generationMetaKey] == saved.Generation && run.Metadata[completeMetaKey] == "true"
		}
		all = append(all, p)
	}
	slices.SortStableFunc(all, func(a, b progress) int { return a.updated.Compare(b.updated) })
	return all
}
