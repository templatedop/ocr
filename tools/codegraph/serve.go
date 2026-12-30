package main

import (
	"context"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"codegraph/internal/graph"
)

type nameInput struct {
	Name string `json:"name" jsonschema:"the name to look up"`
}

type tableInput struct {
	Table string `json:"table" jsonschema:"table name, with or without its schema"`
}

type routeInput struct {
	Path string `json:"path,omitempty" jsonschema:"part of a path or method, such as /policies; empty lists every route"`
}

// newServer offers the graph over MCP. The graph is built on first use, so the
// client's start-up does not wait for it.
func newServer(build func() (*graph.Graph, error)) *mcp.Server {
	load := sync.OnceValues(build)
	server := mcp.NewServer(&mcp.Implementation{Name: "codegraph", Version: "0.1.0"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name: "impact_of",
		Description: "Shows what depends on a Go function, method, type, field or constant: callers in other files, " +
			"workflows that start it as an activity by name, HTTP routes that reach it, and the SQL tables it touches. " +
			"Use it when a change could break code outside the diff. " +
			"Prefer it to a text search for method names that many types share. " +
			`name is "Type.Method", "Func", "Type.Field" or "path/file.go:line".`,
	}, tool(load, func(in nameInput) string { return in.Name }, (*graph.Graph).Describe))
	mcp.AddTool(server, &mcp.Tool{
		Name: "workflow_links",
		Description: "Shows both sides of a Temporal name: who starts an activity or workflow and which function runs it, " +
			"or who sends and who receives a signal or query. name is the registered name, for example an activity name string.",
	}, tool(load, func(in nameInput) string { return in.Name }, links))
	mcp.AddTool(server, &mcp.Tool{
		Name: "table_users",
		Description: "Lists every function in the repository that reads and writes a SQL table, with file and line. " +
			"One call replaces the text searches for a table name.",
	}, tool(load, func(in tableInput) string { return in.Table }, tableUsers))
	mcp.AddTool(server, &mcp.Tool{
		Name: "http_routes",
		Description: "Lists the HTTP routes the module registers, each with its handler function, file and line. " +
			"Use it instead of a text search for GET, POST, PUT or DELETE registrations, for example to check for duplicate paths.",
	}, tool(load, func(in routeInput) string { return in.Path }, routes))
	return server
}

func tool[In any](load func() (*graph.Graph, error), key func(In) string, answer func(*graph.Graph, string) string) mcp.ToolHandlerFor[In, any] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		g, err := load()
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: answer(g, key(in))}}}, nil, nil
	}
}

func serve(ctx context.Context, build func() (*graph.Graph, error)) error {
	return newServer(build).Run(ctx, &mcp.StdioTransport{})
}
