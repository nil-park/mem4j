package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/memtext"
)

func parseScopeList(args []string) (parsedCommand, error) {
	fs, cred := newFlagSet("scope list")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return parsedCommand{
		credPath: *cred,
		exec: func(ctx context.Context, s *graph.Store, stdout, _ io.Writer) error {
			scopes, err := s.ListScopes(ctx)
			if err != nil {
				return err
			}
			memtext.WriteScopes(stdout, scopes)
			return nil
		},
	}, nil
}

func parseScopeCreate(args []string) (parsedCommand, error) {
	fs, cred := newFlagSet("scope create")
	name := fs.String("name", "", "scope name")
	desc := fs.String("description", "", "short description of the scope")
	disable := fs.Bool("disable-model-invocation", false, "require explicit user invocation")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	n, d := memtext.NormalizeText(*name), memtext.NormalizeText(*desc)
	if n == "" || d == "" {
		return parsedCommand{}, errors.New("scope create requires -name and -description")
	}
	if strings.HasPrefix(strings.TrimSpace(n), "-") {
		return parsedCommand{}, fmt.Errorf("scope create: name %q must not start with '-'", n)
	}
	return parsedCommand{
		credPath: *cred,
		exec: func(ctx context.Context, s *graph.Store, stdout, _ io.Writer) error {
			if err := s.CreateScope(ctx, n, d, *disable); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "created scope %q\n", n)
			return nil
		},
	}, nil
}

func parseScopeEdit(args []string) (parsedCommand, error) {
	fs, cred := newFlagSet("scope edit")
	name := fs.String("name", "", "scope name")
	desc := fs.String("description", "", "new short description")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	n, d := memtext.NormalizeText(*name), memtext.NormalizeText(*desc)
	if n == "" || d == "" {
		return parsedCommand{}, errors.New("scope edit requires -name and -description")
	}
	return parsedCommand{
		credPath: *cred,
		exec: func(ctx context.Context, s *graph.Store, stdout, _ io.Writer) error {
			if err := s.EditScope(ctx, n, d); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "updated scope %q\n", n)
			return nil
		},
	}, nil
}

func parseScopeDelete(args []string) (parsedCommand, error) {
	fs, cred := newFlagSet("scope delete")
	name := fs.String("name", "", "scope name")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	n := memtext.NormalizeText(*name)
	if n == "" {
		return parsedCommand{}, errors.New("scope delete requires -name")
	}
	return parsedCommand{
		credPath: *cred,
		exec: func(ctx context.Context, s *graph.Store, stdout, _ io.Writer) error {
			if err := s.DeleteScope(ctx, n); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "deleted scope %q\n", n)
			return nil
		},
	}, nil
}
