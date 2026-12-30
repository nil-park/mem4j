package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var errRequestTooLarge = fmt.Errorf("the request is larger than the server limit of %d MiB", MaxRequestBytes>>20)

// ErrOutcomeUnknown marks a failed change that the server may have saved.
var ErrOutcomeUnknown = errors.New("the change may have been saved; look it up before trying again")

type MemoryResult struct {
	Text string
	// IsNotice means that Text only says nothing was found.
	IsNotice bool
}

type MemoryTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	ReadOnly    bool
}

func (c *Client) ListMemoryTools(ctx context.Context) ([]MemoryTool, error) {
	session, err := c.connectMCP(ctx)
	if err != nil {
		return nil, err
	}
	defer session.Close()

	var tools []MemoryTool
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("list mem4j server tools: %w", err)
		}
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("encode the input schema of %s: %w", tool.Name, err)
		}
		tools = append(tools, MemoryTool{
			Name: tool.Name, Description: tool.Description, InputSchema: schema,
			ReadOnly: tool.Annotations != nil && tool.Annotations.ReadOnlyHint,
		})
	}
	return tools, nil
}

// CallMemoryTool never sends a call again, because a repeated creation would
// store the same memory twice.
func (c *Client) CallMemoryTool(ctx context.Context, tool string, input any) (MemoryResult, error) {
	session, err := c.connectMCP(ctx)
	if err != nil {
		return MemoryResult{}, err
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: input})
	if err != nil {
		err = fmt.Errorf("call mem4j server: %w", err)
		if !readsMemory(tool) && !isRejected(err) {
			err = fmt.Errorf("%w (%w)", err, ErrOutcomeUnknown)
		}
		return MemoryResult{}, err
	}
	var text strings.Builder
	for _, content := range res.Content {
		if t, ok := content.(*mcp.TextContent); ok {
			text.WriteString(t.Text)
		}
	}
	if res.IsError {
		if res.Meta[OutcomeUnknownMetaKey] == true && !readsMemory(tool) {
			return MemoryResult{}, fmt.Errorf("%s (%w)", text.String(), ErrOutcomeUnknown)
		}
		return MemoryResult{}, errors.New(text.String())
	}
	return MemoryResult{Text: text.String(), IsNotice: res.Meta[NoticeMetaKey] == true}, nil
}

func (c *Client) connectMCP(ctx context.Context) (*mcp.ClientSession, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "mem4j", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             c.baseURL + MCPPath,
		HTTPClient:           &http.Client{Transport: apiKeyTransport{c.apiKey}, CheckRedirect: c.http.CheckRedirect},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to mem4j server: %w", err)
	}
	return session, nil
}

func readsMemory(tool string) bool {
	switch tool[strings.LastIndex(tool, "_")+1:] {
	case "list", "get", "recall", "neighbors", "query":
		return true
	}
	return false
}

// isRejected reports whether the server refused the call before running it.
func isRejected(err error) bool {
	return errors.Is(err, errAPIKeyRejected) || errors.Is(err, errRequestTooLarge)
}

type apiKeyTransport struct{ apiKey string }

func (t apiKeyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.apiKey)
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		err = errAPIKeyRejected
	case http.StatusRequestEntityTooLarge:
		err = errRequestTooLarge
	default:
		return resp, nil
	}
	resp.Body.Close()
	return nil, err
}
