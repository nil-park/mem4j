package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/remote"
)

func parseReminderCommand(args []string, stdin io.Reader) (parsedCommand, error) {
	if len(args) == 0 {
		return parsedCommand{}, errors.New("usage: mem4j reminder <recall|get|create|edit|link|unlink|delete> [flags]")
	}
	if cmd, ok, err := handleResourceHelp("reminder", args, stdin); ok {
		return cmd, err
	}
	switch args[0] {
	case "recall":
		return parseReminderRecall(args[1:], stdin)
	case "get":
		return parseGet("reminder", args[1:])
	case "create":
		return parseReminderCreate(args[1:], stdin)
	case "edit":
		return parseReminderEdit(args[1:], stdin)
	case "link", "unlink":
		return parseScopeLink("reminder", args[0], args[1:])
	case "delete":
		return parseKeyDelete("reminder", args[1:])
	default:
		return parsedCommand{}, fmt.Errorf("unknown reminder action %q", args[0])
	}
}

func parseReminderRecall(args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet("reminder recall")
	query := fs.String("query", "", "conversation context text to match against reminder descriptions")
	file := fs.String("file", "", "path to query text file, or '-' for stdin")
	threshold := fs.Float64("threshold", graph.DefaultThreshold, "minimum cosine similarity score (-1..1)")
	limit := fs.Int("limit", graph.DefaultLimit, "maximum number of reminders to return")
	var scopes scopeList
	fs.Var(&scopes, "scope", "active scope name, repeatable")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	text, err := requiredTextInput(fs, "query", *query, *file, stdin)
	if err != nil {
		return parsedCommand{}, err
	}
	return callTool("reminder_recall", remote.ReminderRecallInput{
		RecallOptions: remote.RecallOptions{Query: text, Threshold: threshold, Limit: limit},
		Scopes:        scopes,
	})
}

func parseReminderCreate(args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet("reminder create")
	key := fs.String("key", "", "unique reminder key (auto-generated 10-char ID if omitted)")
	title := fs.String("title", "", "short reminder title")
	desc := fs.String("description", "", "trigger description used for embedding")
	body := fs.String("body", "", "reminder body text")
	file := fs.String("file", "", "path to body file, or '-' for stdin")
	var scopes scopeList
	fs.Var(&scopes, "scope", "scope name, repeatable")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	text, err := requiredTextInput(fs, "body", *body, *file, stdin)
	if err != nil {
		return parsedCommand{}, err
	}
	return callTool("reminder_create", remote.ReminderCreateInput{Key: *key, Title: *title, Description: *desc, Body: text, Scopes: scopes})
}

func parseReminderEdit(args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet("reminder edit")
	key := fs.String("key", "", "reminder key")
	title := fs.String("title", "", "new reminder title")
	desc := fs.String("description", "", "new trigger description")
	body := fs.String("body", "", "new reminder body text")
	file := fs.String("file", "", "path to new body file, or '-' for stdin")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	text, err := textInput(fs, "body", *body, *file, stdin)
	if err != nil {
		return parsedCommand{}, err
	}
	return callTool("reminder_edit", remote.ReminderEditInput{
		Key: *key, Title: optionalFlag(fs, "title", title), Description: optionalFlag(fs, "description", desc), Body: text,
	})
}
