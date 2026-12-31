package distill

import (
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/gcs"
)

func TestListProgress(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	type run struct {
		metadata map[string]string
		age      time.Duration
	}
	record := func(status, generation, complete string) run {
		return run{map[string]string{"status": status, "generation": generation, "complete": complete}, time.Minute}
	}
	failed, running, done := record("error", "7", "true"), record("running", "7", "true"), record("ok", "7", "true")
	killed := running
	killed.age = 2 * time.Hour
	for name, c := range map[string]struct {
		runs    []run // oldest first
		due     bool
		stopped bool
		state   State
	}{
		"never distilled":             {nil, true, false, StateWaiting},
		"up to date":                  {[]run{done}, false, false, StateDone},
		"saved again":                 {[]run{record("ok", "6", "true")}, true, false, StateWaiting},
		"sections left":               {[]run{record("ok", "7", "false")}, true, false, StateWaiting},
		"record without metadata":     {[]run{{age: time.Minute}}, true, false, StateWaiting},
		"failed twice":                {[]run{failed, killed}, true, false, StateFailed},
		"failed three times":          {[]run{failed, killed, failed}, false, true, StateStopped},
		"failed after a success":      {[]run{done, failed}, true, false, StateFailed},
		"three failures after one":    {[]run{done, failed, failed, failed}, false, true, StateStopped},
		"success resets the failures": {[]run{failed, failed, failed, done}, false, false, StateDone},
		"third attempt runs":          {[]run{failed, failed, running}, false, true, StateRunning},
		"failed after a killed run":   {[]run{running, failed}, true, false, StateFailed},
	} {
		var records []gcs.Object
		for i, r := range c.runs {
			dir := "distill/codex/s/" + string(rune('1'+i))
			records = append(records, gcs.Object{Name: dir + "/report.md"},
				gcs.Object{Name: dir + "/run.json", Metadata: r.metadata, Updated: now.Add(-r.age)})
		}
		// Another session with the same ID must not be affected.
		records = append(records, gcs.Object{Name: "distill/agy/s/1/run.json", Metadata: failed.metadata})
		all := ListProgress([]gcs.Object{{Name: "transcripts/codex/s.jsonl.gz", Generation: "7"}}, records)
		if len(all) != 1 || all[0].IsDue() != c.due || all[0].IsStopped() != c.stopped || all[0].State(now) != c.state {
			t.Errorf("%s: %+v, state %s", name, all, all[0].State(now))
		}
	}
}

func TestListProgressStartsWithTheOldestChange(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	all := ListProgress([]gcs.Object{
		{Name: "transcripts/agy/new.jsonl.gz", Updated: day.AddDate(0, 0, 1)},
		{Name: "transcripts/agy/not-a-conversation"},
		{Name: "transcripts/codex/old.jsonl.gz", Updated: day},
	}, nil)
	if len(all) != 2 || all[0].ID != "old" || all[1].ID != "new" {
		t.Errorf("got %+v", all)
	}
}
