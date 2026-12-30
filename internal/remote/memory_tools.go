package remote

const (
	MCPPath = "/mcp"
	// NoticeMetaKey marks a tool result that only says nothing was found.
	NoticeMetaKey = "mem4j/notice"
	// OutcomeUnknownMetaKey marks a failed call that may still have changed
	// memories.
	OutcomeUnknownMetaKey = "mem4j/outcome-unknown"
)

// The types below are the arguments of the memory tools. A pointer tells an
// omitted value from an empty or zero one.

type ScopeCreateInput struct {
	Name                   string `json:"name"`
	Description            string `json:"description"`
	DisableModelInvocation bool   `json:"disableModelInvocation,omitempty" jsonschema:"activate only when the user asks for the scope"`
}

type ScopeEditInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type NameInput struct {
	Name string `json:"name"`
}

type KeyInput struct {
	Key string `json:"key"`
}

type GetInput struct {
	Key      string `json:"key"`
	BodyOnly bool   `json:"bodyOnly,omitempty" jsonschema:"return the exact body and nothing else"`
}

type HubLinkInput struct {
	From string `json:"from"`
	To   string `json:"to"`
	Type string `json:"type" jsonschema:"UPPER_SNAKE_CASE, e.g. USES"`
}

type NeighborsInput struct {
	Name  string `json:"name"`
	Depth *int   `json:"depth,omitempty" jsonschema:"1 to 3, default 1"`
}

type InstructionRecallInput struct {
	Scopes []string `json:"scopes" jsonschema:"all active scopes"`
}

type InstructionCreateInput struct {
	Key    string   `json:"key"`
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Scopes []string `json:"scopes"`
}

type InstructionEditInput struct {
	Key   string  `json:"key"`
	Title *string `json:"title,omitempty"`
	Body  *string `json:"body,omitempty"`
}

type ScopeLinkInput struct {
	Key   string `json:"key"`
	Scope string `json:"scope"`
}

type RecallOptions struct {
	Query     string   `json:"query"`
	Threshold *float64 `json:"threshold,omitempty" jsonschema:"minimum similarity from -1 to 1, default 0.75"`
	Limit     *int     `json:"limit,omitempty" jsonschema:"default 5"`
}

type ReminderRecallInput struct {
	RecallOptions
	Scopes []string `json:"scopes" jsonschema:"all active scopes"`
}

type ReminderCreateInput struct {
	Key         string   `json:"key,omitempty" jsonschema:"generated when omitted"`
	Title       string   `json:"title"`
	Description string   `json:"description" jsonschema:"when to show it, in words the user's prompt would use"`
	Body        string   `json:"body"`
	Scopes      []string `json:"scopes"`
}

type ReminderEditInput struct {
	Key         string  `json:"key"`
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
	Body        *string `json:"body,omitempty"`
}

type EntityCreateInput struct {
	Name        string `json:"name"`
	Description string `json:"description" jsonschema:"role and aliases, used for search"`
}

type EntityEditInput struct {
	Name        string  `json:"name"`
	NewName     *string `json:"newName,omitempty"`
	Description *string `json:"description,omitempty"`
}

type EntityInput struct {
	Entity string `json:"entity"`
}

type FactRecallInput struct {
	RecallOptions
	Entities []string `json:"entities,omitempty" jsonschema:"only memories linked to any of these"`
}

type StatementCreateInput struct {
	Key         string   `json:"key,omitempty" jsonschema:"generated when omitted"`
	Title       string   `json:"title"`
	Description *string  `json:"description,omitempty" jsonschema:"text used for search, default body"`
	Body        string   `json:"body"`
	Entities    []string `json:"entities"`
}

type EventCreateInput struct {
	StatementCreateInput
	OccurredAt string `json:"occurredAt" jsonschema:"YYYY-MM-DD or RFC3339"`
}

type StatementEditInput struct {
	Key         string  `json:"key"`
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty" jsonschema:"text used for search"`
	Body        *string `json:"body,omitempty"`
}

type EventEditInput struct {
	StatementEditInput
	OccurredAt *string `json:"occurredAt,omitempty" jsonschema:"YYYY-MM-DD or RFC3339"`
}

type EntityLinkInput struct {
	Key    string `json:"key"`
	Entity string `json:"entity"`
}

type GraphQueryInput struct {
	Cypher string `json:"cypher"`
}
