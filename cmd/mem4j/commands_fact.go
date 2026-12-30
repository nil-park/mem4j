package main

import (
	"fmt"
	"io"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/remote"
)

// parseFactCommand serves statements and events, which differ only in the time of an event.
func parseFactCommand(resource string, args []string, stdin io.Reader) (parsedCommand, error) {
	if len(args) == 0 {
		return parsedCommand{}, fmt.Errorf("usage: mem4j %s <list|get|recall|create|edit|link|unlink|delete> [flags]", resource)
	}
	if cmd, ok, err := handleResourceHelp(resource, args, stdin); ok {
		return cmd, err
	}
	switch args[0] {
	case "list":
		return parseFactList(resource, args[1:])
	case "get":
		return parseGet(resource, args[1:])
	case "recall":
		return parseFactRecall(resource, args[1:], stdin)
	case "create":
		return parseFactCreate(resource, args[1:], stdin)
	case "edit":
		return parseFactEdit(resource, args[1:], stdin)
	case "link", "unlink":
		return parseFactLink(resource, args[0], args[1:])
	case "delete":
		return parseKeyDelete(resource, args[1:])
	default:
		return parsedCommand{}, fmt.Errorf("unknown %s action %q", resource, args[0])
	}
}

func parseFactList(resource string, args []string) (parsedCommand, error) {
	fs := newFlagSet(resource + " list")
	entity := fs.String("entity", "", "entity name")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool(resource+"_list", remote.EntityInput{Entity: *entity})
}

func parseFactRecall(resource string, args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet(resource + " recall")
	query := fs.String("query", "", "query text to match against embeddings")
	file := fs.String("file", "", "path to query text file, or '-' for stdin")
	threshold := fs.Float64("threshold", graph.DefaultThreshold, "minimum cosine similarity score (-1..1)")
	limit := fs.Int("limit", graph.DefaultLimit, "maximum number of results to return")
	var entities scopeList
	fs.Var(&entities, "entity", "optional entity name filter, repeatable")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	text, err := requiredTextInput(fs, "query", *query, *file, stdin)
	if err != nil {
		return parsedCommand{}, err
	}
	return callTool(resource+"_recall", remote.FactRecallInput{
		RecallOptions: remote.RecallOptions{Query: text, Threshold: threshold, Limit: limit},
		Entities:      entities,
	})
}

func parseFactCreate(resource string, args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet(resource + " create")
	key := fs.String("key", "", "unique key (auto-generated 10-char ID if omitted)")
	title := fs.String("title", "", "short "+resource+" title")
	desc := fs.String("description", "", "embedding description (defaults to body if omitted)")
	body := fs.String("body", "", "body text")
	file := fs.String("file", "", "path to body file, or '-' for stdin")
	var occurredAt *string
	if resource == "event" {
		occurredAt = fs.String("occurred-at", "", "UTC timestamp or date (YYYY-MM-DD or RFC3339)")
	}
	var entities scopeList
	fs.Var(&entities, "entity", "entity name, repeatable")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	text, err := requiredTextInput(fs, "body", *body, *file, stdin)
	if err != nil {
		return parsedCommand{}, err
	}
	input := remote.StatementCreateInput{
		Key: *key, Title: *title, Description: optionalFlag(fs, "description", desc), Body: text, Entities: entities,
	}
	if occurredAt != nil {
		return callTool("event_create", remote.EventCreateInput{StatementCreateInput: input, OccurredAt: *occurredAt})
	}
	return callTool("statement_create", input)
}

func parseFactEdit(resource string, args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet(resource + " edit")
	key := fs.String("key", "", resource+" key")
	title := fs.String("title", "", "new "+resource+" title")
	desc := fs.String("description", "", "new embedding description (re-embedded)")
	body := fs.String("body", "", "new body text")
	file := fs.String("file", "", "path to new body file, or '-' for stdin")
	var occurredAt *string
	if resource == "event" {
		occurredAt = fs.String("occurred-at", "", "new UTC timestamp or date (YYYY-MM-DD or RFC3339)")
	}
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	text, err := textInput(fs, "body", *body, *file, stdin)
	if err != nil {
		return parsedCommand{}, err
	}
	input := remote.StatementEditInput{
		Key: *key, Title: optionalFlag(fs, "title", title), Description: optionalFlag(fs, "description", desc), Body: text,
	}
	if occurredAt != nil {
		return callTool("event_edit", remote.EventEditInput{StatementEditInput: input, OccurredAt: optionalFlag(fs, "occurred-at", occurredAt)})
	}
	return callTool("statement_edit", input)
}

func parseFactLink(resource, action string, args []string) (parsedCommand, error) {
	fs := newFlagSet(resource + " " + action)
	key := fs.String("key", "", resource+" key")
	entity := fs.String("entity", "", "entity name")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool(resource+"_"+action, remote.EntityLinkInput{Key: *key, Entity: *entity})
}
