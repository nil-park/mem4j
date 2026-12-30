package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nil-park/mem4j/internal/remote"
)

func parseInstructionRecall(args []string) (parsedCommand, error) {
	fs := newFlagSet("instruction recall")
	statePath := fs.String("state", "", "session state file to merge active scopes into")
	var scopes scopeList
	fs.Var(&scopes, "scope", "active scope name, repeatable")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	if len(scopes) == 0 && *statePath == "" {
		return parsedCommand{}, errors.New("instruction recall requires at least one -scope or -state")
	}
	// The server checks this too, but only after the state file is saved.
	for _, sc := range scopes {
		if strings.TrimSpace(sc) == "" {
			return parsedCommand{}, errors.New("instruction recall: -scope cannot be empty")
		}
		if strings.HasPrefix(strings.TrimSpace(sc), "-") {
			return parsedCommand{}, fmt.Errorf("instruction recall: -scope %q must not start with '-'", sc)
		}
	}
	input := &remote.InstructionRecallInput{Scopes: scopes}
	call := &memoryCall{tool: "instruction_recall", input: input}
	if *statePath != "" {
		call.prepare = func(stderr io.Writer) error {
			active, err := activateScopes(*statePath, scopes, stderr)
			input.Scopes = active
			return err
		}
	}
	return parsedCommand{call: call}, nil
}

// activateScopes saves the scopes in the session state and returns every active scope.
func activateScopes(statePath string, scopes []string, stderr io.Writer) (active []string, err error) {
	err = withStateLock(statePath, func() error {
		st, err := loadSessionState(statePath)
		if err != nil {
			return err
		}
		next, resolved, blocked, err := applyInstructionRecallScopes(st, scopes)
		if len(blocked) > 0 {
			fmt.Fprintf(stderr, "mem4j: excluded scopes skipped: %s\n", strings.Join(blocked, ", "))
		}
		if err != nil {
			return err
		}
		active = resolved
		return saveSessionState(statePath, next)
	})
	return active, err
}

func parseInstructionCreate(args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet("instruction create")
	key := fs.String("key", "", "unique instruction key")
	title := fs.String("title", "", "short instruction title")
	body := fs.String("body", "", "instruction body text")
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
	return callTool("instruction_create", remote.InstructionCreateInput{Key: *key, Title: *title, Body: text, Scopes: scopes})
}

func parseInstructionEdit(args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet("instruction edit")
	key := fs.String("key", "", "instruction key")
	title := fs.String("title", "", "new instruction title")
	body := fs.String("body", "", "new instruction body text")
	file := fs.String("file", "", "path to new body file, or '-' for stdin")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	text, err := textInput(fs, "body", *body, *file, stdin)
	if err != nil {
		return parsedCommand{}, err
	}
	return callTool("instruction_edit", remote.InstructionEditInput{Key: *key, Title: optionalFlag(fs, "title", title), Body: text})
}

// parseScopeLink serves both instructions and reminders.
func parseScopeLink(resource, action string, args []string) (parsedCommand, error) {
	fs := newFlagSet(resource + " " + action)
	key := fs.String("key", "", resource+" key")
	scope := fs.String("scope", "", "scope name")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool(resource+"_"+action, remote.ScopeLinkInput{Key: *key, Scope: *scope})
}

// parseGet serves every kind of memory that has a key.
func parseGet(resource string, args []string) (parsedCommand, error) {
	fs := newFlagSet(resource + " get")
	key := fs.String("key", "", resource+" key")
	file := fs.String("file", "", "path to write only the body to, for 'edit -file'; '-' for stdout")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	call := &memoryCall{tool: resource + "_get", input: remote.GetInput{Key: *key, BodyOnly: flagProvided(fs, "file")}}
	if flagProvided(fs, "file") {
		if *file == "" {
			return parsedCommand{}, errors.New("-file cannot be empty")
		}
		if *file != "-" {
			call.outFile = *file
		}
	}
	return parsedCommand{call: call}, nil
}

// parseKeyDelete serves every kind of memory that has a key.
func parseKeyDelete(resource string, args []string) (parsedCommand, error) {
	fs := newFlagSet(resource + " delete")
	key := fs.String("key", "", resource+" key")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool(resource+"_delete", remote.KeyInput{Key: *key})
}
