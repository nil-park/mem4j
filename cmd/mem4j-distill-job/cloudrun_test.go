package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

func TestIsRunningReadsEveryPageAndSkipsItself(t *testing.T) {
	last := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/projects/p/locations/r/jobs/j/executions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.URL.Query().Get("pageToken") == "" {
			fmt.Fprint(w, `{"executions":[{"name":"projects/1/locations/r/jobs/j/executions/self"}],"nextPageToken":"a&b"}`)
			return
		}
		fmt.Fprintf(w, `{"executions":[{"name":"projects/1/locations/r/jobs/j/executions/other"%s}]}`, last)
	}))
	defer srv.Close()
	c := cloudRun{srv.Client(), srv.URL + "/"}
	if running, err := c.isRunning(t.Context(), "projects/p/locations/r/jobs/j", "self"); err != nil || !running {
		t.Errorf("running = %v, %v", running, err)
	}
	last = `,"completionTime":"2026-12-31T00:00:00Z"`
	if running, err := c.isRunning(t.Context(), "projects/p/locations/r/jobs/j", "self"); err != nil || running {
		t.Errorf("running = %v, %v", running, err)
	}
}

type transport func(*http.Request) (int, string)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) {
	code, body := f(r)
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestStartIsNeverRepeated(t *testing.T) {
	for _, c := range []struct {
		code       int
		body, want string // empty for an error
	}{
		{200, `{"name":"operations/o","metadata":{"name":"executions/e"}}`, "executions/e"},
		{200, `{"name":"operations/o"}`, ""},
		{503, `{"error":{"message":"busy"}}`, ""},
	} {
		requests := 0
		run := cloudRun{&http.Client{Transport: transport(func(r *http.Request) (int, string) {
			requests++
			raw, _ := io.ReadAll(r.Body)
			if want := `{"overrides":{"containerOverrides":[{"args":["distill","-session=s"]}]}}`; string(raw) != want || r.URL.Path != "/jobs/j:run" {
				t.Errorf("%s %s", r.URL, raw)
			}
			return c.code, c.body
		})}, "https://run.test/"}
		got, err := run.start(t.Context(), "jobs/j", []string{"distill", "-session=s"})
		if got != c.want || (err == nil) != (c.want != "") || requests != 1 {
			t.Errorf("%s: got %q, %v after %d requests", c.body, got, err, requests)
		}
	}
}

func TestWait(t *testing.T) {
	const running, failed, succeeded = `{}`, `{"completionTime":"2026-12-31T00:00:00Z"}`, `{"completionTime":"2026-12-31T00:00:00Z","succeededCount":1}`
	outage := slices.Repeat([]string{""}, maxPollFailures-1)
	for name, c := range map[string]struct {
		answers []string // empty for HTTP 503
		want    bool
		wantErr bool
	}{
		"succeeds":             {[]string{running, succeeded}, true, false},
		"fails":                {[]string{running, failed}, false, false},
		"two short outages":    {slices.Concat(outage, []string{running}, outage, []string{succeeded}), true, false},
		"an outage that lasts": {slices.Concat(outage, []string{"", succeeded}), false, true},
	} {
		synctest.Test(t, func(t *testing.T) {
			polls := 0
			run := cloudRun{&http.Client{Transport: transport(func(*http.Request) (int, string) {
				polls++
				if answer := c.answers[polls-1]; answer != "" {
					return 200, answer
				}
				return 503, ""
			})}, "https://run.test/"}
			if got, err := run.wait(t.Context(), "executions/e"); got != c.want || (err != nil) != c.wantErr {
				t.Errorf("%s: got %v, %v", name, got, err)
			}
		})
	}
}
