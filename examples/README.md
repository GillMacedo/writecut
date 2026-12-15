# Examples

- `chat/`: a made-up service with a public server (`WriteTimeout: 15 * time.Second`) and an admin server without one. Its tests (`cd examples/chat && go test ./...`) start both with the timeout shortened to 300ms: the SSE, NDJSON and proxied streams on the public server stop after 6 of 30 lines with `unexpected EOF`, the stream under `http.TimeoutHandler` answers 500 "streaming unsupported", and the stream that lifts its deadline and the admin stream arrive whole. writecut reports four problems.
- `healthy/`: the same kinds of handlers written so nothing cuts them. writecut must stay quiet, and its test reads every stream whole.
- `mcp/`: an MCP server built with the official Go SDK v1.9.1 (vendored, Go 1.25 or newer) on a server with a 10s WriteTimeout. Its tests show a slow tool call failing with EOF, working without the timeout and working with a wrapper that lifts the deadline, and an SSE session failing after the timeout. writecut reports both handlers.
- `testdata/cut/`: the first 1500 bytes of `healthy/main.go`, to show exit 3 on a file cut off partway. Go tools ignore `testdata`.

Each example has its own go.mod, so the root module's `go test ./...` doesn't build them. `tests/` in the root runs their tests.
