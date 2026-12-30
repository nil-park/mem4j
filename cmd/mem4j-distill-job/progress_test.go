package main

import (
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/gcs"
)

func TestListProgress(t *testing.T) {
	record := func(status, generation, complete string) map[string]string {
		return map[string]string{"status": status, "generation": generation, "complete": complete}
	}
	failed, killed := record("error", "7", "true"), record("running", "7", "true")
	done := record("ok", "7", "true")
	for name, c := range map[string]struct {
		runs    []map[string]string // oldest first
		due     bool
		stopped bool
	}{
		"never distilled":             {nil, true, false},
		"up to date":                  {[]map[string]string{done}, false, false},
		"saved again":                 {[]map[string]string{record("ok", "6", "true")}, true, false},
		"sections left":               {[]map[string]string{record("ok", "7", "false")}, true, false},
		"record without metadata":     {[]map[string]string{nil}, true, false},
		"failed twice":                {[]map[string]string{failed, killed}, true, false},
		"failed three times":          {[]map[string]string{failed, killed, failed}, false, true},
		"failed after a success":      {[]map[string]string{done, failed}, true, false},
		"three failures after one":    {[]map[string]string{done, failed, failed, failed}, false, true},
		"success resets the failures": {[]map[string]string{failed, failed, failed, done}, false, false},
	} {
		var records []gcs.Object
		for i, metadata := range c.runs {
			dir := "distill/codex/s/" + string(rune('1'+i))
			records = append(records, gcs.Object{Name: dir + "/report.md"}, gcs.Object{Name: dir + "/run.json", Metadata: metadata})
		}
		// Another session with the same ID must not be affected.
		records = append(records, gcs.Object{Name: "distill/agy/s/1/run.json", Metadata: failed})
		all := listProgress([]gcs.Object{{Name: "transcripts/codex/s.jsonl.gz", Generation: "7"}}, records)
		if len(all) != 1 || all[0].isDue() != c.due || all[0].isStopped() != c.stopped {
			t.Errorf("%s: %+v", name, all)
		}
	}
}

func TestListProgressStartsWithTheOldestChange(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	all := listProgress([]gcs.Object{
		{Name: "transcripts/agy/new.jsonl.gz", Updated: day.AddDate(0, 0, 1)},
		{Name: "transcripts/agy/not-a-conversation"},
		{Name: "transcripts/codex/old.jsonl.gz", Updated: day},
	}, nil)
	if len(all) != 2 || all[0].id != "old" || all[1].id != "new" {
		t.Errorf("got %+v", all)
	}
}
