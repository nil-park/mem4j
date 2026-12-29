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

func parseGraphCommand(args []string, stdin io.Reader) (parsedCommand, error) {
	if len(args) == 0 {
		return parsedCommand{}, errors.New("usage: mem4j graph <query> [flags]")
	}
	if cmd, ok, err := handleResourceHelp("graph", args, stdin); ok {
		return cmd, err
	}
	switch args[0] {
	case "query":
		return parseGraphQuery(args[1:], stdin)
	default:
		return parsedCommand{}, fmt.Errorf("unknown graph action %q", args[0])
	}
}

func parseGraphQuery(args []string, stdin io.Reader) (parsedCommand, error) {
	fs, cred := newFlagSet("graph query")
	cypher := fs.String("cypher", "", "read-only Cypher query")
	file := fs.String("file", "", "path to Cypher file, or '-' for stdin")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	q, provided, err := resolveTextInput(fs, "cypher", *cypher, *file, stdin)
	if err != nil {
		return parsedCommand{}, err
	}
	if !provided || strings.TrimSpace(q) == "" {
		return parsedCommand{}, errors.New("graph query requires a non-empty -cypher or -file")
	}
	return parsedCommand{
		credPath: *cred,
		exec: func(ctx context.Context, s *graph.Store, stdout, _ io.Writer) error {
			rows, err := s.Query(ctx, q)
			if err != nil {
				return err
			}
			return memtext.WriteJSONLines(stdout, rows)
		},
	}, nil
}
