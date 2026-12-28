// Package query turns a prompt into the entities and search terms to recall.
package query

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	Effort      = "low"
	MaxEntities = 3
	MaxTerms    = 4
)

//go:embed prompts/query.md
var SystemPrompt string

const Schema = `{
  "type": "object",
  "properties": {
    "entities": {"type": "array", "items": {"type": "string"}},
    "queries": {"type": "array", "items": {"type": "string"}}
  },
  "required": ["entities", "queries"],
  "additionalProperties": false
}`

type Turn struct {
	User      string
	Assistant string
}

type Input struct {
	Entities        []string
	DefaultEntities []string
	ActiveScopes    []string
	WorkingDir      string
	Turns           []Turn
	Prompt          string
}

type Result struct {
	Entities []string
	Queries  []string
}

func BuildInput(in Input) string {
	var b strings.Builder
	b.WriteString("<entities>\n")
	if len(in.Entities) > 0 {
		b.WriteString(strings.Join(in.Entities, "\n"))
	} else {
		b.WriteString("(none)")
	}
	b.WriteString("\n</entities>\n<default_entities>\n")
	if len(in.DefaultEntities) > 0 {
		b.WriteString(strings.Join(in.DefaultEntities, "\n"))
	} else {
		b.WriteString("(none)")
	}
	b.WriteString("\n</default_entities>\n<active_scopes>\n")
	if len(in.ActiveScopes) > 0 {
		b.WriteString(strings.Join(in.ActiveScopes, ", "))
	} else {
		b.WriteString("(none)")
	}
	b.WriteString("\n</active_scopes>\n<working_directory>")
	b.WriteString(in.WorkingDir)
	b.WriteString("</working_directory>\n<recent_turns>\n")
	for _, t := range in.Turns {
		b.WriteString("<user>")
		b.WriteString(t.User)
		b.WriteString("</user>\n")
		if strings.TrimSpace(t.Assistant) != "" {
			b.WriteString("<assistant>")
			b.WriteString(t.Assistant)
			b.WriteString("</assistant>\n")
		}
	}
	b.WriteString("</recent_turns>\n<current_user_prompt>")
	b.WriteString(in.Prompt)
	b.WriteString("</current_user_prompt>\n")
	return b.String()
}

func ParseOutput(raw, source string) (Result, error) {
	trimmed := strings.TrimSpace(raw)
	if a, z := strings.IndexByte(trimmed, '{'), strings.LastIndexByte(trimmed, '}'); a >= 0 && z > a {
		trimmed = trimmed[a : z+1]
	}
	var parsed struct {
		Entities []string `json:"entities"`
		Queries  []string `json:"queries"`
	}
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return Result{}, fmt.Errorf("parse %s query payload: %w", source, err)
	}
	if parsed.Entities == nil || parsed.Queries == nil {
		return Result{}, fmt.Errorf("%s query output missing required fields", source)
	}
	return Result{
		Entities: parsed.Entities,
		Queries:  parsed.Queries,
	}, nil
}
