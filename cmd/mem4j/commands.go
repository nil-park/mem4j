package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/nil-park/mem4j/internal/memtext"
)

type parsedCommand struct {
	helpText string
	call     *memoryCall
	exec     func(stdout, stderr io.Writer) error
}

type scopeList []string

func (s *scopeList) String() string { return strings.Join(*s, ", ") }

func (s *scopeList) Set(v string) error {
	*s = append(*s, memtext.NormalizeText(v))
	return nil
}

// parseCommand reads the flags and any body input before the server is contacted.
func parseCommand(args []string, stdin io.Reader) (parsedCommand, error) {
	cmd, err := dispatchCommand(args, stdin)
	var h helpRequest
	if errors.As(err, &h) {
		return parsedCommand{helpText: h.text}, nil
	}
	return cmd, err
}

func dispatchCommand(args []string, stdin io.Reader) (parsedCommand, error) {
	if len(args) == 0 {
		return parsedCommand{}, errors.New("usage: mem4j <scope|instruction|reminder|entity|statement|event|graph|hook|siwc|view> [action] [flags]")
	}
	switch args[0] {
	case "help":
		return parseHelpCommand(args[1:], stdin)
	case "-h", "--help", "-help":
		return parsedCommand{helpText: rootHelp()}, nil
	case "view":
		return parseViewCommand(args[1:])
	case "siwc":
		return parseSIWCCommand(args[1:], stdin)
	case "scope":
		return parseScopeCommand(args[1:], stdin)
	case "instruction":
		return parseInstructionCommand(args[1:], stdin)
	case "reminder":
		return parseReminderCommand(args[1:], stdin)
	case "entity":
		return parseEntityCommand(args[1:], stdin)
	case "statement":
		return parseFactCommand("statement", args[1:], stdin)
	case "event":
		return parseFactCommand("event", args[1:], stdin)
	case "graph":
		return parseGraphCommand(args[1:], stdin)
	case "hook":
		return parseHookCommand(args[1:], stdin)
	default:
		return parsedCommand{}, fmt.Errorf("unknown resource %q (expected scope, instruction, reminder, entity, statement, event, graph, hook, siwc, or view)", args[0])
	}
}

func parseScopeCommand(args []string, stdin io.Reader) (parsedCommand, error) {
	if len(args) == 0 {
		return parsedCommand{}, errors.New("usage: mem4j scope <list|create|edit|link|unlink|neighbors|delete> [flags]")
	}
	if cmd, ok, err := handleResourceHelp("scope", args, stdin); ok {
		return cmd, err
	}
	switch args[0] {
	case "list":
		return parseHubList("scope", args[1:])
	case "create":
		return parseScopeCreate(args[1:])
	case "edit":
		return parseScopeEdit(args[1:])
	case "link", "unlink":
		return parseHubLink("scope", args[0], args[1:])
	case "neighbors":
		return parseHubNeighbors("scope", args[1:])
	case "delete":
		return parseHubDelete("scope", args[1:])
	default:
		return parsedCommand{}, fmt.Errorf("unknown scope action %q", args[0])
	}
}

func parseInstructionCommand(args []string, stdin io.Reader) (parsedCommand, error) {
	if len(args) == 0 {
		return parsedCommand{}, errors.New("usage: mem4j instruction <recall|get|create|edit|link|unlink|delete> [flags]")
	}
	if cmd, ok, err := handleResourceHelp("instruction", args, stdin); ok {
		return cmd, err
	}
	switch args[0] {
	case "recall":
		return parseInstructionRecall(args[1:])
	case "get":
		return parseGet("instruction", args[1:])
	case "create":
		return parseInstructionCreate(args[1:], stdin)
	case "edit":
		return parseInstructionEdit(args[1:], stdin)
	case "link", "unlink":
		return parseScopeLink("instruction", args[0], args[1:])
	case "delete":
		return parseKeyDelete("instruction", args[1:])
	default:
		return parsedCommand{}, fmt.Errorf("unknown instruction action %q", args[0])
	}
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return helpRequest{text: formatFlagHelp(fs)}
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	return nil
}

func flagProvided(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}
