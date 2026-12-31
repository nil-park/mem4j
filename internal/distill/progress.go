package distill

import (
	"path"
	"slices"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/gcs"
)

// MaxFailures in a row stop the automatic distillation of a conversation.
const MaxFailures = 3

// JobTimeLimit is the time limit of the distill job in Terraform. A record that
// was not saved for longer belongs to a job that was killed.
const JobTimeLimit = time.Hour

// Records of a section are saved in RecordPrefix + Run.Dir().
const (
	RecordPrefix = "distill/"
	RecordFile   = "run.json"
)

// Metadata of RecordFile, so that listing the records is enough to find the
// conversations to distill.
const (
	StatusMetaKey     = "status"
	GenerationMetaKey = "generation" // of the conversation
	CompleteMetaKey   = "complete"   // "true" when the section reaches the end of the conversation
)

// Log messages that end a cycle of the orchestrator. The web viewer finds the
// last cycle by them.
const (
	CycleFinishedLog = "cycle finished"
	JobFailedLog     = "job failed"
)

type Session struct {
	Harness conversation.Harness
	ID      string
}

// Progress is how far one conversation is distilled.
type Progress struct {
	Session
	Conversation gcs.Object
	Succeeded    bool // at least once
	Failures     int  // since the last success, including a run that has not ended
	upToDate     bool // the last success covers the whole conversation
	unendedSince time.Time
}

func (p Progress) IsStopped() bool { return p.Failures >= MaxFailures }

// IsDue must not be used while a distill job runs, because its record would
// count as a failure.
func (p Progress) IsDue() bool { return !p.IsStopped() && (p.Failures > 0 || !p.upToDate) }

type State string

const (
	StateDone    State = "done"
	StateWaiting State = "waiting"
	StateRunning State = "running"
	StateFailed  State = "failed"
	StateStopped State = "stopped"
)

// State can be used while a distill job runs.
func (p Progress) State(now time.Time) State {
	switch {
	case now.Sub(p.unendedSince) < JobTimeLimit:
		return StateRunning
	case p.IsStopped():
		return StateStopped
	case p.Failures > 0:
		return StateFailed
	case p.upToDate:
		return StateDone
	default:
		return StateWaiting
	}
}

// ListProgress returns the conversation that has waited longest first. Both
// arguments are in ascending order of their names.
func ListProgress(conversations, records []gcs.Object) []Progress {
	runs := map[string][]gcs.Object{}
	for _, record := range records {
		if path.Base(record.Name) == RecordFile {
			dir := path.Dir(path.Dir(record.Name))
			runs[dir] = append(runs[dir], record)
		}
	}
	var all []Progress
	for _, saved := range conversations {
		harness, id, ok := conversation.ParseObjectName(saved.Name)
		if !ok {
			continue
		}
		p := Progress{Session: Session{harness, id}, Conversation: saved}
		for _, run := range runs[RecordPrefix+SessionDir(harness, id)] {
			status, known := run.Metadata[StatusMetaKey]
			p.unendedSince = time.Time{}
			if status == string(StatusRunning) {
				p.unendedSince = run.Updated
			}
			// The only record without metadata is a success from before it existed.
			if known && status != string(StatusOK) {
				p.Failures++
				continue
			}
			p.Succeeded, p.Failures = true, 0
			p.upToDate = run.Metadata[GenerationMetaKey] == saved.Generation && run.Metadata[CompleteMetaKey] == "true"
		}
		all = append(all, p)
	}
	slices.SortStableFunc(all, func(a, b Progress) int { return a.Conversation.Updated.Compare(b.Conversation.Updated) })
	return all
}
