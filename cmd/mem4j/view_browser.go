package main

import (
	"fmt"
	"io"
	"os/exec"
	"runtime"
)

var openBrowserFunc = openBrowser

func browserCommand(goos, url string) (string, []string) {
	switch goos {
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}
	case "darwin":
		return "open", []string{url}
	default:
		return "xdg-open", []string{url}
	}
}

func openBrowser(url string) error {
	name, args := browserCommand(runtime.GOOS, url)
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func openViewerURL(url string, stderr io.Writer) {
	if err := openBrowserFunc(url); err != nil && stderr != nil {
		fmt.Fprintf(stderr, "mem4j view: open browser: %v\n", err)
	}
}
