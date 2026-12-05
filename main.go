package main

import (
	"context"
	_ "embed"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"os"
	"path/filepath"
	"strings"
	_ "time/tzdata"
)

//go:embed ui/dist/index.html
var dashboard string

const uri = "ui://codex-context-panel/dashboard"
const mime = "text/html;profile=mcp-app"

func serve(ctx context.Context) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	root := os.Getenv("CODEX_CONTEXT_LOG_ROOT")
	if root == "" {
		root = os.Getenv("CODEX_HOME")
	}
	if root == "" {
		root = filepath.Join(home, ".codex")
	}
	dir := os.Getenv("CODEX_CONTEXT_DATA")
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(base, "codex-context-panel")
	}
	s, err := openIndex(root, dir)
	if err != nil {
		return fmt.Errorf("cannot open local usage index")
	}
	defer s.db.Close()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { s.run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	srv := mcp.NewServer(&mcp.Implementation{Name: "codex-context-panel", Version: "0.2.1"}, nil)
	for _, entry := range []string{"global", "thread"} {
		resource := uri
		html := dashboard
		if entry == "thread" {
			// Both entry points share the bundle. The thread resource starts in session view.
			resource += "/thread"
			html = strings.Replace(html, "<body>", `<body data-view="thread">`, 1)
		}
		srv.AddResource(&mcp.Resource{Name: "Codex Context Monitor", URI: resource, MIMEType: mime}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: resource, MIMEType: mime, Text: html}}}, nil
		})
		meta := mcp.Meta{"ui": map[string]any{"resourceUri": resource}, "openai/ui": map[string]any{"entrypoints": []any{map[string]string{"type": entry}}}}
		tool := &mcp.Tool{Name: "open_" + entry + "_panel", Description: "Open Codex Context Monitor", Meta: meta, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}
		if entry == "global" {
			tool.Title = "Content meter"
		}
		mcp.AddTool(srv, tool, func(ctx context.Context, _ *mcp.CallToolRequest, a Args) (*mcp.CallToolResult, Result, error) {
			r, err := s.query(ctx, "get_status", a)
			return nil, r, err
		})
	}
	for name, description := range map[string]string{"get_status": "Read indexing status and revision", "list_sessions": "List local sessions ranked by usage", "get_overview": "Read filtered daily usage and session rankings", "get_session": "Read usage and turns for a selected thread", "get_turn": "Read recorded responses, actions, and cache usage for a selected turn"} {
		t := &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}, Meta: mcp.Meta{"ui": map[string]any{"visibility": []string{"app"}}}}
		mcp.AddTool(srv, t, func(ctx context.Context, _ *mcp.CallToolRequest, a Args) (*mcp.CallToolResult, Result, error) {
			r, err := s.query(ctx, name, a)
			return &mcp.CallToolResult{Content: []mcp.Content{}}, r, err
		})
	}
	return srv.Run(ctx, &mcp.StdioTransport{})
}
func main() {
	if err := serve(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "context monitor could not start or complete the MCP session")
		os.Exit(1)
	}
}
