package distill

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

const memoryNamespace = "memory"

// changeArguments are what the model has to add to every change. They go to
// the run record, and the server never sees them.
type changeArguments struct {
	Reason          string `json:"reason"`
	EvidencePrompts []int  `json:"evidencePrompts"`
}

const changeProperties = `{
	"reason": {"type": "string", "description": "why this change is needed, in Korean"},
	"evidencePrompts": {"type": "array", "items": {"type": "integer"}, "description": "numbers of the prompts that support the change, at least one of them in the section"}
}`

// memoryToolset leaves out the tools that change instructions, because only
// the user changes those.
func memoryToolset(tools []remote.MemoryTool) (namespace siwc.ToolNamespace, writes map[string]bool, err error) {
	namespace = siwc.ToolNamespace{Name: memoryNamespace, Description: "Look up and change the shared memories."}
	writes = map[string]bool{}
	for _, tool := range tools {
		if !tool.ReadOnly && strings.HasPrefix(tool.Name, "instruction_") {
			continue
		}
		schema := tool.InputSchema
		if !tool.ReadOnly {
			if schema, err = requireChangeArguments(schema); err != nil {
				return siwc.ToolNamespace{}, nil, fmt.Errorf("input schema of %s: %w", tool.Name, err)
			}
		}
		writes[tool.Name] = !tool.ReadOnly
		namespace.Functions = append(namespace.Functions, siwc.FunctionTool{Name: tool.Name, Description: tool.Description, Parameters: schema})
	}
	if len(namespace.Functions) == 0 {
		return siwc.ToolNamespace{}, nil, errors.New("the server has no memory tools")
	}
	return namespace, writes, nil
}

func requireChangeArguments(schema json.RawMessage) (json.RawMessage, error) {
	var object, properties map[string]json.RawMessage
	var required []string
	if err := json.Unmarshal(schema, &object); err != nil {
		return nil, err
	}
	for name, out := range map[string]any{"properties": &properties, "required": &required} {
		if raw, ok := object[name]; ok {
			if err := json.Unmarshal(raw, out); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	// This adds to the properties that are already there.
	if err := json.Unmarshal([]byte(changeProperties), &properties); err != nil {
		return nil, err
	}
	var err error
	if object["properties"], err = json.Marshal(properties); err != nil {
		return nil, err
	}
	if object["required"], err = json.Marshal(append(required, "reason", "evidencePrompts")); err != nil {
		return nil, err
	}
	return json.Marshal(object)
}

// splitChangeArguments checks what changeArguments needs and returns the
// arguments that belong to the memory tool.
func splitChangeArguments(arguments json.RawMessage, allowed []int, lastPrompt int) (changeArguments, json.RawMessage, error) {
	var why changeArguments
	var rest map[string]json.RawMessage
	if err := json.Unmarshal(arguments, &rest); err != nil {
		return why, nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if err := json.Unmarshal(arguments, &why); err != nil {
		return why, nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(why.Reason) == "" {
		return why, nil, errors.New("reason cannot be empty")
	}
	slices.Sort(why.EvidencePrompts)
	why.EvidencePrompts = slices.Compact(why.EvidencePrompts)
	inSection := false
	for _, prompt := range why.EvidencePrompts {
		if prompt < 1 || prompt > lastPrompt {
			return why, nil, fmt.Errorf("evidence prompt %d does not exist", prompt)
		}
		inSection = inSection || slices.Contains(allowed, prompt)
	}
	if !inSection {
		return why, nil, fmt.Errorf("evidencePrompts needs at least one prompt of the section: %v", allowed)
	}
	delete(rest, "reason")
	delete(rest, "evidencePrompts")
	raw, err := json.Marshal(rest)
	return why, raw, err
}
