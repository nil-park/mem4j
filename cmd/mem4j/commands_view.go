package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const viewListenAddr = "127.0.0.1:17474"

func parseViewCommand(args []string) (parsedCommand, error) {
	fs := flag.NewFlagSet("view", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return parsedCommand{
		execNoStore: func(stdout, stderr io.Writer) error {
			return runViewCommand(stdout, stderr)
		},
	}, nil
}

func runViewCommand(stdout, stderr io.Writer) error {
	roots, err := defaultViewSessionRoots()
	if err != nil {
		return err
	}
	vs := newViewServer(roots)

	ln, err := net.Listen("tcp", viewListenAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", viewListenAddr, err)
	}
	defer ln.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go vs.runPoller(ctx, time.Second)

	srv := &http.Server{
		Handler:           vs.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	url := "http://" + viewListenAddr
	fmt.Fprintf(stdout, "%s\n", url)

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	openViewerURL(url, stderr)

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
