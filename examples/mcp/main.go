// Command mcp is a made-up MCP server over Streamable HTTP, built with the
// official Go SDK. Its http.Server has a WriteTimeout, so a tool call that
// takes longer fails on the client.
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// work is how long the report tool takes. Tests make it shorter.
var work = 20 * time.Second

type reportArgs struct {
	Days int `json:"days"`
}

func newServer(addr string) *http.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "reports", Version: "0.1.0"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "build_report", Description: "Builds a usage report"},
		func(ctx context.Context, req *mcp.CallToolRequest, args reportArgs) (*mcp.CallToolResult, any, error) {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(work):
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "report ready"}}}, nil, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
	mux := http.NewServeMux()
	mux.Handle("/mcp", handler)
	// The older SSE transport, for clients that don't speak Streamable HTTP.
	mux.Handle("/sse", mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return s }, nil))
	return &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
}

func main() {
	addr := flag.String("addr", "localhost:8090", "address")
	flag.Parse()
	log.Fatal(newServer(*addr).ListenAndServe())
}
