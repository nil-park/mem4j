package distill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

// maxModelCalls stops a run that never finishes. Retries do not count.
const maxModelCalls = 60

// toolTimeout is longer than the time the server allows itself.
const toolTimeout = 2 * time.Minute

type MemoryServer interface {
	ListMemoryTools(ctx context.Context) ([]remote.MemoryTool, error)
	CallMemoryTool(ctx context.Context, tool string, input any) (remote.MemoryResult, error)
}

// Responder sends one request to the model and returns how often it had to
// send it again.
type Responder func(ctx context.Context, req siwc.ResponsesRequest) (res siwc.ResponsesResult, retries int, err error)

type Distiller struct {
	Memory  MemoryServer
	Respond Responder
	Model   string
	Effort  string
	// Save stores the record before every model call and every change, so that
	// a run that is killed still leaves one.
	Save func(Run) error
}

// Distill saves memories from firstItem to the end of the conversation.
// earlier holds changes of runs that failed after they changed memories. The
// first failure stops it, and the finished sections keep their records.
func (d *Distiller) Distill(ctx context.Context, conv Conversation, firstItem int, earlier []Change) error {
	listCtx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	tools, err := d.Memory.ListMemoryTools(listCtx)
	if err != nil {
		return err
	}
	memory, writes, err := memoryToolset(tools)
	if err != nil {
		return err
	}
	for _, section := range splitItems(conv.Items, firstItem, len(conv.Items), maxSectionBytes) {
		input, err := buildInput(conv, section, earlier)
		if err != nil {
			return err
		}
		record, err := newRun(conv, section)
		if err != nil {
			return err
		}
		record.Model, record.Effort, record.InstructionsHash = d.Model, d.Effort, textHash(instructions)
		a := &agent{Distiller: d, conv: conv, writes: writes, run: record}
		err = a.distill(ctx, siwc.ResponsesRequest{
			SessionID: fmt.Sprintf("mem4j-distill-%s-%d", conv.SessionID, a.run.StartedAt.UnixMilli()),
			Model:     d.Model,
			Reasoning: &siwc.ReasoningConfig{Effort: d.Effort},
			Input: []siwc.InputItem{
				siwc.InputMessage{Role: "developer", Content: strings.TrimSpace(instructions)},
				siwc.InputMessage{Role: "user", Content: input},
			},
			Tools: []siwc.ToolNamespace{conversationTools, memory},
		})
		finishedAt := time.Now().UTC()
		a.run.FinishedAt, a.run.Status = &finishedAt, StatusOK
		if err != nil {
			a.run.Status, a.run.Error = StatusError, err.Error()
		}
		if err := errors.Join(err, d.Save(a.run)); err != nil {
			return fmt.Errorf("distill items %d to %d: %w", section.FirstItem, section.LastItem, err)
		}
	}
	return nil
}

func (d *Distiller) queryGraph(ctx context.Context, cypher string) (string, error) {
	res, err := d.Memory.CallMemoryTool(ctx, "graph_query", remote.GraphQueryInput{Cypher: cypher})
	return res.Text, err
}

// errSaveRecord ends a run, because changes without a record cannot be undone.
var errSaveRecord = errors.New("save the run record")

type agent struct {
	*Distiller
	conv   Conversation
	writes map[string]bool // every memory tool, and whether it changes memories
	run    Run
}

// distill calls the model until it answers without calling a tool.
func (a *agent) distill(ctx context.Context, req siwc.ResponsesRequest) error {
	for range maxModelCalls {
		if err := a.Save(a.run); err != nil {
			return err
		}
		start := time.Now()
		res, retries, err := a.Respond(ctx, req)
		call := newModelCall(a.Model, res.Usage, res.Text)
		call.DurationMs, call.Retries = time.Since(start).Milliseconds(), retries
		if err != nil {
			call.Error = err.Error()
		}
		a.run.ModelCalls = append(a.run.ModelCalls, call)
		a.run.CostUSD += call.CostUSD
		if err != nil {
			return fmt.Errorf("call the model: %w", err)
		}

		calls, err := res.FunctionCalls()
		if err != nil {
			return err
		}
		if len(calls) == 0 {
			if a.run.Report = strings.TrimSpace(res.Text); a.run.Report == "" {
				return errors.New("the model ended without a report")
			}
			return nil
		}
		for _, item := range res.Output {
			req.Input = append(req.Input, item)
		}
		for _, call := range calls {
			output, err := a.callTool(ctx, call)
			if err != nil {
				return err
			}
			req.Input = append(req.Input, siwc.FunctionCallOutput{CallID: call.CallID, Output: output})
		}
	}
	return fmt.Errorf("the model did not finish within %d calls", maxModelCalls)
}

// callTool returns most failures to the model, which can correct its call. An
// error means that no further call can work.
func (a *agent) callTool(ctx context.Context, call siwc.FunctionCall) (string, error) {
	a.run.ToolCalls = append(a.run.ToolCalls, ToolCall{ModelCall: len(a.run.ModelCalls), Tool: call.Namespace + "." + call.Name, Arguments: json.RawMessage(call.Arguments)})
	record := &a.run.ToolCalls[len(a.run.ToolCalls)-1]
	if !json.Valid(record.Arguments) {
		quoted, err := encodeJSON(call.Arguments)
		if err != nil {
			return "", err
		}
		record.Arguments = quoted
	}
	start := time.Now()
	toolCtx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	output, err := a.runTool(toolCtx, call, record)
	record.DurationMs, record.Output = time.Since(start).Milliseconds(), output
	if err != nil {
		record.Error = err.Error()
		output = "error: " + record.Error
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(err, remote.ErrSetup) || errors.Is(err, errSaveRecord) {
		return "", err
	}
	return output, nil
}

func (a *agent) runTool(ctx context.Context, call siwc.FunctionCall, record *ToolCall) (string, error) {
	arguments := json.RawMessage(call.Arguments)
	if call.Namespace == conversationNamespace {
		return callConversationTool(a.conv.Items[:a.run.Section.LastItem], call.Name, arguments)
	}
	writes, known := a.writes[call.Name]
	if call.Namespace != memoryNamespace || !known {
		return "", fmt.Errorf("unknown tool %s.%s", call.Namespace, call.Name)
	}
	if !writes {
		var in map[string]json.RawMessage
		if err := json.Unmarshal(arguments, &in); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		res, err := a.Memory.CallMemoryTool(ctx, call.Name, in)
		return res.Text, err
	}
	why, arguments, err := splitChangeArguments(arguments, a.run.Section.evidencePrompts(a.conv.Items), a.run.Section.LastPrompt)
	if err != nil {
		return "", err
	}
	change := &Change{Tool: call.Name, Reason: why.Reason, EvidencePrompts: why.EvidencePrompts}
	return a.saveChange(ctx, arguments, change, func() error {
		record.Change = change
		if err := a.Save(a.run); err != nil {
			record.Change = nil // It is never sent.
			return fmt.Errorf("%w: %w", errSaveRecord, err)
		}
		return nil
	})
}
