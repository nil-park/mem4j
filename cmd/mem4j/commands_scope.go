package main

import "github.com/nil-park/mem4j/internal/remote"

func parseScopeCreate(args []string) (parsedCommand, error) {
	fs := newFlagSet("scope create")
	name := fs.String("name", "", "scope name")
	desc := fs.String("description", "", "short description of the scope")
	disable := fs.Bool("disable-model-invocation", false, "require explicit user invocation")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool("scope_create", remote.ScopeCreateInput{Name: *name, Description: *desc, DisableModelInvocation: *disable})
}

func parseScopeEdit(args []string) (parsedCommand, error) {
	fs := newFlagSet("scope edit")
	name := fs.String("name", "", "scope name")
	desc := fs.String("description", "", "new short description")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool("scope_edit", remote.ScopeEditInput{Name: *name, Description: *desc})
}
