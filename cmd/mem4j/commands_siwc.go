package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

func parseSIWCCommand(args []string, stdin io.Reader) (parsedCommand, error) {
	if len(args) == 0 {
		return parsedCommand{}, errors.New("usage: mem4j siwc <login|logout|status|ping>")
	}
	if cmd, ok, err := handleResourceHelp("siwc", args, stdin); ok {
		return cmd, err
	}
	action := args[0]
	fs := flag.NewFlagSet("siwc "+action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	switch action {
	case "login", "logout", "status", "ping":
	default:
		return parsedCommand{}, fmt.Errorf("unknown siwc action %q", action)
	}
	if err := parseFlags(fs, args[1:]); err != nil {
		return parsedCommand{}, err
	}
	return parsedCommand{
		execNoStore: func(stdout, stderr io.Writer) error {
			serverURL, err := configuredServerURL()
			if err != nil {
				return err
			}
			server, err := openServer(serverURL)
			if err != nil {
				return err
			}
			switch action {
			case "login":
				return runSIWCLogin(server, stdout, stderr)
			case "logout":
				return runSIWCLogout(server, stdout)
			case "status":
				return runSIWCStatus(server, stdout)
			case "ping":
				return runSIWCPing(server, stdout)
			default:
				return fmt.Errorf("unknown siwc action %q", action)
			}
		},
	}, nil
}

func runSIWCLogin(server *remote.Client, stdout, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	status, err := siwc.NewLoginClient(server).Login(ctx, func(authURL string) error {
		if err := openBrowserFunc(authURL); err != nil {
			fmt.Fprintln(stdout, "Could not open the browser automatically. Open this URL to sign in:")
			fmt.Fprintln(stdout, authURL)
			if stderr != nil {
				fmt.Fprintf(stderr, "mem4j siwc login: open browser: %v\n", err)
			}
		} else {
			fmt.Fprintln(stdout, "Waiting for ChatGPT sign-in in the browser...")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if status.Email != "" {
		fmt.Fprintf(stdout, "signed in: %s\n", status.Email)
	} else {
		fmt.Fprintln(stdout, "signed in")
	}
	if loginExp := status.LoginExpiresAt; !loginExp.IsZero() {
		fmt.Fprintf(stdout, "login expires: %s (if unused)\n", loginExp.Local().Format(time.RFC3339))
	}
	return nil
}

func runSIWCLogout(server *remote.Client, stdout io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := server.SIWCLogout(ctx)
	if err != nil {
		return err
	}
	if res.AlreadySignedOut {
		fmt.Fprintln(stdout, "already signed out")
		return nil
	}
	fmt.Fprintln(stdout, "signed out")
	if !res.RevocationConfirmed && !res.RevocationSkipped {
		fmt.Fprintf(stdout, "warning: remote revocation was not confirmed (%s); you can disconnect the app in ChatGPT settings\n", res.RevocationError)
	}
	return nil
}

func runSIWCStatus(server *remote.Client, stdout io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	status, err := server.SIWCStatus(ctx)
	if err != nil {
		return err
	}
	writeSIWCStatus(status, time.Now(), stdout)
	return nil
}

func writeSIWCStatus(status siwc.Status, now time.Time, stdout io.Writer) {
	if !status.SignedIn {
		fmt.Fprintln(stdout, "status: signed out")
		if status.Email != "" {
			fmt.Fprintf(stdout, "email: %s\n", status.Email)
		}
		if status.NeedsConsent {
			fmt.Fprintln(stdout, "needs consent: true")
		}
		return
	}
	fmt.Fprintln(stdout, "status: signed in")
	if status.Email != "" {
		fmt.Fprintf(stdout, "email: %s\n", status.Email)
	}
	if loginExp := status.LoginExpiresAt; !loginExp.IsZero() {
		state := "valid"
		if !now.Before(loginExp) {
			state = "expired"
		}
		fmt.Fprintf(stdout, "login expires: %s (%s, if unused)\n", loginExp.Local().Format(time.RFC3339), state)
	}
	if !status.AccessTokenExpiresAt.IsZero() {
		fmt.Fprintf(stdout, "access token expires: %s (auto-renews)\n", status.AccessTokenExpiresAt.Local().Format(time.RFC3339))
	}
	if status.PlanUsage {
		fmt.Fprintln(stdout, "plan usage: enabled")
	} else {
		fmt.Fprintln(stdout, "plan usage: disabled")
	}
}

func runSIWCPing(server *remote.Client, stdout io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := server.SIWCPing(ctx)
	if res.Refreshed {
		fmt.Fprintf(stdout, "refresh: %s\n", res.RefreshDuration.Round(time.Millisecond))
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "status: ok")
	fmt.Fprintf(stdout, "model: %s\n", res.Model)
	fmt.Fprintf(stdout, "elapsed: %s\n", res.Elapsed.Round(time.Millisecond))
	return nil
}

// configuredServerURL ignores unrelated mistakes in the config file, so that
// they do not block signing in.
func configuredServerURL() (string, error) {
	path, err := defaultConfigPath()
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read hook config: %w", err)
	}
	var cfg struct {
		Default struct {
			ServerURL string `json:"serverUrl"`
		} `json:"default"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", fmt.Errorf("parse hook config %s: %w", path, err)
	}
	return cfg.Default.ServerURL, nil
}
