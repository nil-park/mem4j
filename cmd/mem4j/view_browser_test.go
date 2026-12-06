package main

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestBrowserCommand(t *testing.T) {
	const url = "http://127.0.0.1:43210"
	cases := []struct {
		goos     string
		wantName string
		wantArgs []string
	}{
		{
			goos:     "windows",
			wantName: "rundll32",
			wantArgs: []string{"url.dll,FileProtocolHandler", url},
		},
		{
			goos:     "darwin",
			wantName: "open",
			wantArgs: []string{url},
		},
		{
			goos:     "linux",
			wantName: "xdg-open",
			wantArgs: []string{url},
		},
		{
			goos:     "freebsd",
			wantName: "xdg-open",
			wantArgs: []string{url},
		},
	}

	for _, tc := range cases {
		t.Run(tc.goos, func(t *testing.T) {
			gotName, gotArgs := browserCommand(tc.goos, url)
			if gotName != tc.wantName {
				t.Fatalf("name = %q, want %q", gotName, tc.wantName)
			}
			if !reflect.DeepEqual(gotArgs, tc.wantArgs) {
				t.Fatalf("args = %v, want %v", gotArgs, tc.wantArgs)
			}
		})
	}
}

func TestOpenViewerURL(t *testing.T) {
	prev := openBrowserFunc
	t.Cleanup(func() { openBrowserFunc = prev })

	t.Run("success", func(t *testing.T) {
		var gotURL string
		openBrowserFunc = func(url string) error {
			gotURL = url
			return nil
		}
		var stderr bytes.Buffer
		openViewerURL("http://127.0.0.1:43210", &stderr)
		if gotURL != "http://127.0.0.1:43210" {
			t.Fatalf("gotURL = %q, want %q", gotURL, "http://127.0.0.1:43210")
		}
		if stderr.Len() != 0 {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("failure logs one line", func(t *testing.T) {
		openBrowserFunc = func(string) error {
			return errors.New("executable not found")
		}
		var stderr bytes.Buffer
		openViewerURL("http://127.0.0.1:43210", &stderr)
		out := stderr.String()
		if !strings.Contains(out, "executable not found") {
			t.Fatalf("stderr = %q, want error message", out)
		}
		if strings.Count(out, "\n") != 1 {
			t.Fatalf("stderr = %q, want exactly one line", out)
		}
	})
}
