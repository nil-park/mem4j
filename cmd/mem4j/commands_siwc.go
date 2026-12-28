package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	credsPath := fs.String("credentials", "", "path to the sign-in file (default: ~/.config/mem4j/.secrets/siwc.json)")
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
			path := *credsPath
			if path == "" {
				var err error
				if path, err = siwc.DefaultCredentialsPath(); err != nil {
					return err
				}
			}
			client := siwc.NewClient(path)
			switch action {
			case "login":
				return runSIWCLogin(client, stdout, stderr)
			case "logout":
				return runSIWCLogout(client, stdout)
			case "status":
				return writeSIWCStatus(path, time.Now(), stdout)
			case "ping":
				return runSIWCPing(client, stdout)
			default:
				return fmt.Errorf("unknown siwc action %q", action)
			}
		},
	}, nil
}

func runSIWCLogin(client *siwc.Client, stdout, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	creds, err := client.Login(ctx, func(authURL string) error {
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
	if creds.Email != "" {
		fmt.Fprintf(stdout, "signed in: %s\n", creds.Email)
	} else {
		fmt.Fprintln(stdout, "signed in")
	}
	if loginExp := creds.LoginExpiresAt(); !loginExp.IsZero() {
		fmt.Fprintf(stdout, "login expires: %s (if unused)\n", loginExp.Local().Format(time.RFC3339))
	}
	return nil
}

func runSIWCLogout(client *siwc.Client, stdout io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := client.Logout(ctx)
	if err != nil {
		return err
	}
	if res.AlreadySignedOut {
		fmt.Fprintln(stdout, "already signed out")
		return nil
	}
	fmt.Fprintln(stdout, "signed out")
	if !res.RevocationConfirmed && !res.RevocationSkipped {
		fmt.Fprintf(stdout, "warning: remote revocation was not confirmed (%v); you can disconnect the app in ChatGPT settings\n", res.RevocationErr)
	}
	return nil
}

func writeSIWCStatus(path string, now time.Time, stdout io.Writer) error {
	creds, exists, err := siwc.LoadCredentials(path)
	if err != nil {
		return err
	}
	if !exists || !creds.HasTokens() {
		fmt.Fprintln(stdout, "status: signed out")
		if creds.Email != "" {
			fmt.Fprintf(stdout, "email: %s\n", creds.Email)
		}
		if creds.NeedsConsent {
			fmt.Fprintln(stdout, "needs consent: true")
		}
		return nil
	}
	fmt.Fprintln(stdout, "status: signed in")
	if creds.Email != "" {
		fmt.Fprintf(stdout, "email: %s\n", creds.Email)
	}
	if loginExp := creds.LoginExpiresAt(); !loginExp.IsZero() {
		state := "valid"
		if !now.Before(loginExp) {
			state = "expired"
		}
		fmt.Fprintf(stdout, "login expires: %s (%s, if unused)\n", loginExp.Local().Format(time.RFC3339), state)
	}
	if !creds.AccessTokenExpiresAt.IsZero() {
		fmt.Fprintf(stdout, "access token expires: %s (auto-renews)\n", creds.AccessTokenExpiresAt.Local().Format(time.RFC3339))
	}
	if creds.HasScope(siwc.PlanUsageScope) {
		fmt.Fprintln(stdout, "plan usage: enabled")
	} else {
		fmt.Fprintln(stdout, "plan usage: disabled")
	}
	return nil
}

func runSIWCPing(client *siwc.Client, stdout io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := client.Ping(ctx)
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
