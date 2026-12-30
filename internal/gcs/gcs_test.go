package gcs

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
)

func testBucket(t *testing.T, handler http.HandlerFunc) *Bucket {
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &Bucket{Client: srv.Client(), BaseURL: srv.URL, Name: "b"}
}

func TestListFollowsPages(t *testing.T) {
	b := testBucket(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("prefix"); got != "distill/a b/" {
			t.Errorf("prefix = %q", got)
		}
		if got := r.URL.Query().Get("fields"); got != "items(name,generation,updated,metadata),nextPageToken" {
			t.Errorf("fields = %q", got)
		}
		if r.URL.Query().Get("pageToken") == "" {
			fmt.Fprint(w, `{"items":[{"name":"1"},{"name":"2"}],"nextPageToken":"next&page"}`)
			return
		}
		if got := r.URL.Query().Get("pageToken"); got != "next&page" {
			t.Errorf("page token = %q", got)
		}
		fmt.Fprint(w, `{"items":[{"name":"3","generation":"17","updated":"2026-12-31T01:02:03Z","metadata":{"k":"v"}}]}`)
	})
	objects, err := b.List(t.Context(), "distill/a b/")
	var names []string
	for _, object := range objects {
		names = append(names, object.Name)
	}
	if err != nil || !slices.Equal(names, []string{"1", "2", "3"}) {
		t.Fatalf("names = %v, err = %v", names, err)
	}
	if last := objects[2]; last.Generation != "17" || last.Metadata["k"] != "v" || last.Updated.Unix() != 1798678923 {
		t.Errorf("last = %+v", last)
	}
}

func TestReadAsksForTheGeneration(t *testing.T) {
	b := testBucket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/storage/v1/b/b/o/x%2Fy" || r.URL.Query().Get("alt") != "media" {
			t.Errorf("URL = %s", r.URL)
		}
		if r.URL.Query().Get("generation") != "7" {
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		fmt.Fprint(w, "data")
	})
	if data, err := b.Read(t.Context(), "x/y", "7"); err != nil || string(data) != "data" {
		t.Errorf("data = %q, err = %v", data, err)
	}
	if _, err := b.Read(t.Context(), "x/y", "6"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestIsTemporary(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&statusError{code: 429}, true},
		{&statusError{code: 503}, true},
		{&statusError{code: 403}, false},
		{ErrNotFound, false},
		{&url.Error{Op: "Get", Err: errors.New("connection reset")}, true},
		{&url.Error{Op: "Get", Err: context.DeadlineExceeded}, false},
	} {
		if got := IsTemporary(fmt.Errorf("wrapped: %w", c.err)); got != c.want {
			t.Errorf("IsTemporary(%v) = %v", c.err, got)
		}
	}
}
