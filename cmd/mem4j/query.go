package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/nil-park/mem4j/internal/remote"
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
	fs := newFlagSet("graph query")
	cypher := fs.String("cypher", "", "read-only Cypher query")
	file := fs.String("file", "", "path to Cypher file, or '-' for stdin")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	text, err := requiredTextInput(fs, "cypher", *cypher, *file, stdin)
	if err != nil {
		return parsedCommand{}, err
	}
	return callTool("graph_query", remote.GraphQueryInput{Cypher: text})
}
