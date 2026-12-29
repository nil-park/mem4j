package main

import (
	"context"
	"fmt"
	"io"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/memtext"
)

func parseHubLink(label, cmdName string, args []string, link bool) (parsedCommand, error) {
	fs, cred := newFlagSet(cmdName)
	from := fs.String("from", "", "source hub name")
	to := fs.String("to", "", "target hub name")
	relType := fs.String("type", "", "relationship type in UPPER_SNAKE_CASE (e.g. USES, DEPENDS_ON)")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	f, t, rt := memtext.NormalizeText(*from), memtext.NormalizeText(*to), memtext.NormalizeText(*relType)
	if f == "" || t == "" || rt == "" {
		return parsedCommand{}, fmt.Errorf("%s requires -from, -to, and -type", cmdName)
	}
	if err := graph.ValidateRelType(rt); err != nil {
		return parsedCommand{}, err
	}
	if f == t {
		return parsedCommand{}, fmt.Errorf("%s: -from and -to cannot be the same", cmdName)
	}
	return parsedCommand{
		credPath: *cred,
		exec: func(ctx context.Context, s *graph.Store, stdout, _ io.Writer) error {
			if err := s.LinkHubs(ctx, label, f, t, rt, link); err != nil {
				return err
			}
			verb := "unlinked"
			if link {
				verb = "linked"
			}
			fmt.Fprintf(stdout, "%s (%q)-[:%s]->(%q)\n", verb, f, rt, t)
			return nil
		},
	}, nil
}

func parseHubNeighbors(label, cmdName string, args []string) (parsedCommand, error) {
	fs, cred := newFlagSet(cmdName)
	name := fs.String("name", "", "starting hub name")
	depth := fs.Int("depth", 1, "traversal depth (1..3)")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	n := memtext.NormalizeText(*name)
	if n == "" {
		return parsedCommand{}, fmt.Errorf("%s requires -name", cmdName)
	}
	if *depth < 1 || *depth > graph.MaxNeighborDepth {
		return parsedCommand{}, fmt.Errorf("%s: -depth must be between 1 and %d", cmdName, graph.MaxNeighborDepth)
	}
	return parsedCommand{
		credPath: *cred,
		exec: func(ctx context.Context, s *graph.Store, stdout, _ io.Writer) error {
			view, err := s.HubNeighbors(ctx, label, n, *depth)
			if err != nil {
				return err
			}
			memtext.WriteNeighbors(stdout, view)
			return nil
		},
	}, nil
}
