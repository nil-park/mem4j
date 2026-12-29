package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/remote"
)

func parseEntityCommand(args []string, stdin io.Reader) (parsedCommand, error) {
	if len(args) == 0 {
		return parsedCommand{}, errors.New("usage: mem4j entity <list|recall|create|edit|link|unlink|neighbors|delete> [flags]")
	}
	if cmd, ok, err := handleResourceHelp("entity", args, stdin); ok {
		return cmd, err
	}
	switch args[0] {
	case "list":
		return parseHubList("entity", args[1:])
	case "recall":
		return parseEntityRecall(args[1:], stdin)
	case "create":
		return parseEntityCreate(args[1:])
	case "edit":
		return parseEntityEdit(args[1:])
	case "link", "unlink":
		return parseHubLink("entity", args[0], args[1:])
	case "neighbors":
		return parseHubNeighbors("entity", args[1:])
	case "delete":
		return parseHubDelete("entity", args[1:])
	default:
		return parsedCommand{}, fmt.Errorf("unknown entity action %q", args[0])
	}
}

func parseEntityRecall(args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet("entity recall")
	query := fs.String("query", "", "query text to match against entity embeddings")
	file := fs.String("file", "", "path to query text file, or '-' for stdin")
	threshold := fs.Float64("threshold", graph.DefaultThreshold, "minimum cosine similarity score (-1..1)")
	limit := fs.Int("limit", graph.DefaultLimit, "maximum number of entities to return")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	text, err := requiredTextInput(fs, "query", *query, *file, stdin)
	if err != nil {
		return parsedCommand{}, err
	}
	return callTool("entity_recall", remote.RecallOptions{Query: text, Threshold: threshold, Limit: limit})
}

func parseEntityCreate(args []string) (parsedCommand, error) {
	fs := newFlagSet("entity create")
	name := fs.String("name", "", "unique entity name")
	desc := fs.String("description", "", "short entity description and aliases")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool("entity_create", remote.EntityCreateInput{Name: *name, Description: *desc})
}

func parseEntityEdit(args []string) (parsedCommand, error) {
	fs := newFlagSet("entity edit")
	name := fs.String("name", "", "entity name")
	newName := fs.String("new-name", "", "new entity name")
	desc := fs.String("description", "", "new entity description (re-embedded)")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool("entity_edit", remote.EntityEditInput{
		Name: *name, NewName: optionalFlag(fs, "new-name", newName), Description: optionalFlag(fs, "description", desc),
	})
}
