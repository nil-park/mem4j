package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"github.com/nil-park/mem4j/internal/remote"
)

func (s *server) memoryMCPHandler() http.Handler {
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "mem4j", Version: "1.0.0"}, nil)
	s.memory.register(mcpServer)
	mcpServer.AddReceivingMiddleware(s.limitAndLogToolCalls)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer }, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: remote.MaxRequestBytes,
		// The API key already stops the DNS rebinding that this check is for,
		// and the check would reject a proxy that connects over loopback.
		DisableLocalhostProtection: true,
	})
}

func (s *server) limitAndLogToolCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok {
			return next(ctx, method, req)
		}
		ctx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		start := time.Now()
		res, err := next(ctx, method, req)
		callErr := err
		if toolRes, ok := res.(*mcp.CallToolResult); ok && toolRes != nil && toolRes.IsError {
			if callErr = toolRes.GetError(); callErr == nil {
				callErr = errors.New("tool call was rejected")
			}
		}
		attrs := []any{"tool", call.Params.Name, "durationMs", time.Since(start).Milliseconds(), "ok", callErr == nil}
		if cause := dependencyFailure(callErr); cause != "" {
			s.logger.Warn("memory tool failed", append(attrs, "error", cause)...)
		} else {
			s.logger.Info("memory tool called", attrs...)
		}
		return res, err
	}
}

// dependencyFailure describes a failure of Neo4j or Vertex AI. It returns ""
// for rejected input, because those messages can quote memories.
func dependencyFailure(err error) string {
	var dbErr *neo4j.Neo4jError
	var embedErr *embedError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &dbErr):
		return dbErr.Code // The message can quote the query.
	case errors.As(err, &embedErr), neo4j.IsConnectivityError(err),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return err.Error()
	}
	return ""
}
