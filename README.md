# writecut: find Go streaming handlers that a WriteTimeout cuts off

[![CI](https://github.com/GillMacedo/writecut/actions/workflows/ci.yml/badge.svg)](https://github.com/GillMacedo/writecut/actions/workflows/ci.yml) [![MIT license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

**A Claude Code skill and Go CLI for Go services that stream over `net/http`. It reads the module's source and reports server-sent events (SSE), flushed NDJSON, `httputil.ReverseProxy` streams and MCP go-sdk Streamable HTTP and SSE handlers that run behind an `http.Server` whose `WriteTimeout` cuts them off, plus streaming handlers wrapped in `http.TimeoutHandler`.**

`http.Server.WriteTimeout` is a deadline for the whole response, counted from when the request was read, and writes or flushes don't move it. Security checklists and linters ask every server to set one, so teams add `WriteTimeout: 30 * time.Second` and every event stream on that server now ends after 30 seconds. The client sees `unexpected EOF` on HTTP/1.1 or `INTERNAL_ERROR` on HTTP/2, and the status was already 200. LLM proxies return truncated completions, an MCP tool call that runs longer than the timeout fails, and browsers quietly reconnect their `EventSource`. Recent reports include xe pull request 139 (chat SSE reaped by a 60s WriteTimeout), trace-proxy issue 4 (streamed completions cut at 120s), go-appkit issue 109 (SSE streams cut every 30s) and gno pull request 6250 (a 250 MB `/genesis` response cut at 30s).

`writecut` runs `go list`, type-checks the module from source, finds every `http.Server` with a `WriteTimeout` and every `http.TimeoutHandler`, and follows each server's handler through muxes, middleware, variables, struct fields, parameters and calls to the functions that stream. A handler that calls `http.NewResponseController(w).SetWriteDeadline` on the way, directly, in a helper or in a wrapping middleware, isn't reported. It never builds or runs your code, never downloads anything, and refuses to give a result when it can't read the input.

## What you can ask Claude

- "Our SSE endpoint disconnects every 30 seconds. Why?"
- "Streamed completions through our Go proxy come back truncated after two minutes."
- "Long MCP tool calls fail with `rejected by transport: ... EOF`. Is it our server?"
- "Review this PR that adds `WriteTimeout` to all our `http.Server`s."
- "Why does `Flush` fail in this handler?"

## Install

As a Claude Code plugin:

    claude plugin marketplace add GillMacedo/writecut
    claude plugin install writecut@writecut-marketplace

Or as a CLI with Go 1.22 or newer. It has no dependencies:

    go run github.com/GillMacedo/writecut/plugin/scripts@v0.1.0 path/to/module

From a clone, use `go run ./plugin/scripts`, or `sh plugin/scripts/run.sh` from any folder. The module you check needs its dependencies in the module cache (`go mod download`).

## Example

`examples/chat` is a made-up service with a public server (`WriteTimeout: 15 * time.Second`) and an admin server without one. Its own tests (`go test ./...` in that folder) start both servers with the timeout shortened to 300ms and show each finding with net/http: `/events`, `/export` and the proxied `/llm/` stream stop after 6 of 30 lines with `unexpected EOF`, `/progress` under `TimeoutHandler` answers 500 "streaming unsupported", and `/watch` (which lifts the deadline) and the admin `/tail` arrive whole.

    $ go run ./plugin/scripts examples/chat
    writecut: 2 packages in the module, 2 that use net/http read. Found 2
    http.Servers, 1 with a WriteTimeout, 1 http.TimeoutHandler and 2 functions that
    stream. 4 problems.

    PROXY  examples/chat/cmd/chat/main.go:45  httputil.NewSingleHostReverseProxy  "/llm/"
      httputil.NewSingleHostReverseProxy serves through the http.Server at
      examples/chat/cmd/chat/main.go:47, which has a WriteTimeout of 15s. A proxied
      response that is still streaming after 15s is cut, and the client gets a
      truncated body. Fix: wrap the proxy in a handler that calls
      http.NewResponseController(w).SetWriteDeadline(time.Time{}) before
      proxy.ServeHTTP, or serve it from a server without a WriteTimeout.

    STREAM  examples/chat/cmd/chat/main.go:75  handleEvents  "GET /events"
      handleEvents reaches Events, which calls Flush inside a loop, and the
      http.Server at examples/chat/cmd/chat/main.go:47 has a WriteTimeout of 15s.
      The connection is closed after 15s, counted from when the request was read, so
      the client sees the stream end early (unexpected EOF on HTTP/1.1,
      INTERNAL_ERROR on HTTP/2). Fix: call
      http.NewResponseController(w).SetWriteDeadline(time.Time{}) at the start of
      the handler, or move a later deadline forward before each write.
      Evidence: it calls Events, which calls Flush inside a loop
      (examples/chat/internal/stream/stream.go:22).

    STREAM  examples/chat/cmd/chat/main.go:80  handleExport  "GET /export"
      handleExport calls Row, which flushes, inside a loop, and the http.Server at
      examples/chat/cmd/chat/main.go:47 has a WriteTimeout of 15s. The connection is
      closed after 15s, counted from when the request was read, so the client sees
      the stream end early (unexpected EOF on HTTP/1.1, INTERNAL_ERROR on HTTP/2).
      Fix: call http.NewResponseController(w).SetWriteDeadline(time.Time{}) at the
      start of the handler, or move a later deadline forward before each write.
      Evidence: calls Row, which flushes, inside a loop
      (examples/chat/cmd/chat/main.go:83).

    TIMEOUTHANDLER  examples/chat/cmd/chat/main.go:110  handleProgress
      handleProgress reaches Events, which calls Flush inside a loop, and it runs
      under the http.TimeoutHandler at examples/chat/cmd/chat/main.go:57.
      TimeoutHandler buffers the whole response, so Flush fails
      (http.ErrNotSupported from ResponseController, a failed http.Flusher type
      assertion) and the client gets nothing until the handler returns, or a 503
      after 1m0s.
      Evidence: it calls Events, which calls Flush inside a loop
      (examples/chat/internal/stream/stream.go:22).

### Healthy code stays quiet

`examples/healthy` has the same kinds of handlers written so nothing cuts them: the deadline lifted through a helper, moved forward before each line, lifted by a middleware around the proxy, a hijacked connection (net/http clears its deadlines), a single flush, a quick handler under `TimeoutHandler`, and a stream on a second server without a timeout behind the same logging middleware. Its test reads every stream whole. `go run` turns every failing exit code into 1, so these use `run.sh` to show the real one:

    $ sh plugin/scripts/run.sh -fail examples/healthy; echo "exit $?"
    writecut: 1 package in the module, 1 that uses net/http read. Found 2
    http.Servers, 1 with a WriteTimeout, 1 http.TimeoutHandler and 2 functions that
    stream. No streaming handler is cut.
    exit 0

### MCP servers

`examples/mcp` serves the official MCP Go SDK (v1.9.1, vendored) on a server with a 10s WriteTimeout. Its tests show a 600ms tool call failing under a 300ms WriteTimeout, working without one and working with the suggested wrapper, and an SSE session failing on its first call after the timeout. It needs Go 1.25 or newer, like the SDK.

    $ go run ./plugin/scripts examples/mcp
    writecut: 1 package in the module, 1 that uses net/http read. Found 1
    http.Server, 1 with a WriteTimeout, 0 http.TimeoutHandlers and 0 functions that
    stream. 2 problems.

    MCP  examples/mcp/main.go:34  mcp.NewStreamableHTTPHandler  "/mcp"
      mcp.NewStreamableHTTPHandler serves through the http.Server at
      examples/mcp/main.go:39, which has a WriteTimeout of 10s. A tool call that
      runs longer than that fails on the client ("rejected by transport: ... EOF"
      with the go-sdk client). Fix: wrap the handler in one that calls
      http.NewResponseController(w).SetWriteDeadline(time.Time{}), or serve MCP from
      a server without a WriteTimeout.

    MCP  examples/mcp/main.go:38  mcp.NewSSEHandler  "/sse"
      mcp.NewSSEHandler serves through the http.Server at examples/mcp/main.go:39,
      which has a WriteTimeout of 10s. Each session's event stream is closed once it
      has been open that long, and every later call in the session fails
      ("connection closed: ... EOF" with the go-sdk client). Fix: wrap the handler
      in one that calls http.NewResponseController(w).SetWriteDeadline(time.Time{}),
      or serve MCP from a server without a WriteTimeout.

### Input it can't trust

A Go file cut off partway gives no result and exit 3, with or without `-fail`:

    $ sh plugin/scripts/run.sh -fail examples/testdata/cut; echo "exit $?"
    writecut: can't check "examples/testdata/cut". No result:
      examples/testdata/cut/main.go: doesn't end with a newline, so it may have been cut off (gofmt always writes one)
      examples/testdata/cut/main.go: doesn't parse as Go: examples/testdata/cut/main.go:52:6: expected '}', found 'EOF'
      package example.com/cut doesn't type-check: examples/testdata/cut/main.go:39:32: undefined: handleEvents
    exit 3

## Usage

    writecut [-fail] [-json] [DIR ...]

- With no argument it checks `.` and the packages below it, like `go list ./...`. `DIR/...` works too, and a `.go` file checks its directory.
- `-fail` exits 1 when there are findings. Notes never fail the run.
- `-json` prints the counts, every finding with its kind, file, line, handler, route, evidence, server and timeout, the notes, and the reasons when the input can't be trusted.
- Exit code 2 means bad usage. **Exit code 3 means the input can't be trusted**, with or without `-fail`: a path that doesn't exist or isn't a directory, a Go file that doesn't parse, doesn't type-check or doesn't end with a newline, a go.mod with no go line, modules missing from the cache, a go line newer than the local Go, no package importing net/http, no `http.Server` or `http.TimeoutHandler` in the module's code, or servers with a WriteTimeout whose handlers all lead to no code writecut can read. It prints why and no result.

## What it reports

| Kind | Meaning |
|---|---|
| STREAM | A handler that calls `Flush` inside a loop, calls a function that flushes inside a loop, or sets `Content-Type: text/event-stream` and flushes, served by an `http.Server` with a WriteTimeout, with no `SetWriteDeadline` call on the way |
| PROXY | An `httputil.ReverseProxy` served that way. It matters when the upstream streams or answers slowly |
| MCP | The MCP go-sdk's `NewStreamableHTTPHandler` (a tool call longer than the timeout fails) or `NewSSEHandler` (the session dies when the timeout passes) served that way |
| TIMEOUTHANDLER | A streaming handler wrapped in `http.TimeoutHandler`, which buffers the response, so `Flush` fails |
| NOTE | A WriteTimeout set from a variable or config, which writecut treats as not 0 and says so in the finding, or a server whose handler leads to no code writecut can read, so nothing it serves was checked |

All kinds count for `-fail`. Any `SetWriteDeadline` call on the response, through `http.ResponseController` or an interface the `ResponseWriter` is asserted to, counts as handled, whatever the deadline. `SetWriteDeadline` on a hijacked `net.Conn` doesn't count, and hijacked connections aren't reported, because net/http clears their deadlines.

## Limits

- **Only servers built in the module's code.** An `http.Server` built by a framework or library (gin's `Run`, echo, fiber, go-appkit) isn't seen. With no `http.Server` and no `TimeoutHandler` at all, writecut exits 3.
- **Only streaming it can see.** Streaming done inside a library writecut doesn't know, such as gin's `Context.Stream` and `SSEvent`, isn't found. Neither are long downloads with `io.Copy` or `http.ServeContent`, which a WriteTimeout also cuts.
- **Over-approximate handler sets.** Everything reachable from a server's `Handler` through references counts as served by it, so a helper shared by two servers can make a stream look like it belongs to both. Parameters are matched to the call that passes them one level deep. A finding names the server and the handler so you can check.
- **Any non-zero timeout cuts.** A finding doesn't depend on how long the stream really runs. A 5-minute WriteTimeout and a stream that ends in a second is still reported.
- **net/http/pprof isn't reported.** In Go 1.27.4 it extends its own deadline for profiles and traces. Go 1.22.12 instead answers 400 "profile duration exceeds server's WriteTimeout" when `seconds` reaches the timeout, and writecut doesn't check for that. Test files aren't read.

## FAQ

**Why does my SSE stream disconnect every 30 seconds in Go?** Usually `http.Server{WriteTimeout: 30 * time.Second}`. The deadline is set once per request and isn't moved by writes. Call `http.NewResponseController(w).SetWriteDeadline(time.Time{})` at the start of the streaming handler (Go 1.20 or newer), or serve streams from a server without a WriteTimeout.

**Does `WriteTimeout` affect websockets?** Not after the upgrade. net/http clears the connection's deadlines on `Hijack`, which gorilla/websocket and coder/websocket use. writecut doesn't report them. Set deadlines on the websocket connection yourself.

**Why does `Flush` fail under `http.TimeoutHandler`?** It writes into a buffer and sends it when the handler returns, so its `ResponseWriter` doesn't implement `http.Flusher` and `ResponseController.Flush` returns `http.ErrNotSupported`.

**Does `ReadTimeout` cut streams too?** No. It covers reading the request: a test here streamed for 2.4 seconds under a 1-second `ReadTimeout` and the client got every event. writecut doesn't check it.

**Does golangci-lint catch this?** No. gosec's G112 and G114 ask for timeouts on servers; nothing checks what they cut.

**Is it an MCP server?** No. It's a skill with Go source and a CLI, so Go is all it needs.

## Tested on

- **net/http itself:** every finding in `examples/chat` and `examples/mcp` is shown by a test in that module, and `examples/healthy` reads every stream whole. `tests/` runs those tests and the binaries.
- **Real code, 2026-12-15,** at the commits shown:
  - xe `8cc209d`: `STREAM` for `handleChatEvents` (api/chat.go:78) on the API server with a 60s WriteTimeout, the bug xe pull request 139 fixes. With that pull request (`9b926b4`) writecut no longer reports it, and still reports a `PROXY` at api/ui.go:28: the UI server, also 60s, proxies `/api/` to the API, chat stream included. I checked both by reading the code and didn't run xe.
  - trace-proxy `bf90f1d`: `PROXY` for its `httputil.ReverseProxy` (internal/traceproxy/proxy.go:163) on a server whose WriteTimeout comes from the environment, as in its issue 4. Not run.
  - pola `8d88f5c`: two `MCP` findings (mcp/server.go:51 and 53) for the go-sdk handlers its MCP plugin mounts under `pola.ListenAndServe`, which sets a 60s WriteTimeout. I traced the path by reading the code and didn't run it. Its issue 151 is about React Suspense streams, which writecut doesn't report, and a dev websocket, which a WriteTimeout doesn't cut because net/http clears deadlines on hijack.
  - pocketbase `7f2773e`: no findings. Its realtime SSE handler lifts the deadline (apis/realtime.go:46). With that call removed, writecut reports `realtimeConnect`. A first version missed it because the handler is set through a second name for the server (`e.Server.Handler`); that case is now handled and tested.
  - ollama `d39d880` and github-mcp-server `0395fa5`: no findings; their servers have no WriteTimeout.
  - centrifugo `bbfd88b`: two `PROXY` findings for the admin web UI proxy (internal/reverseproxy/proxy.go:17) on its two 10s servers. That proxy is for developing the admin UI, so these are true but unlikely to matter.
- **Missed or refused:** go-appkit `24cafa7` (issue 109) builds its server in a dependency, so `preset` exits 3 with "found no http.Server". ntfy `f971c83` and gotify `0bf4a99` exit 3 until their web assets are built, because a `go:embed` pattern matches no files.
- **Bad input exits 3:** every Go file and go.mod of `examples/chat` and `examples/healthy`, one at a time with the others real, replaced by an empty file, binary garbage, its first half and a build log, with and without `-fail`; a build log, a missing path and an empty directory as the argument; a file without a final newline, a type error, a cut at a line end, an empty or garbage go.mod, a go.mod with no go line, a missing module, a module without net/http and one with no server.
- The unit and integration tests pass with Go 1.27.4 (with `-race`) and Go 1.22.12 on Linux arm64. The MCP tests need Go 1.25 and are skipped on 1.22.

Not tested: Windows and macOS, Go versions other than those two, frameworks other than net/http routing (only a stub with gin's shape of `Writer`), mark3labs/mcp-go, a fresh Claude session using the skill, and `go run ...@v0.1.0`, which needs the published tag.

## Contributing

Contributions are welcome, from people and from people working with AI agents. See [CONTRIBUTING.md](CONTRIBUTING.md). Good first issues are [listed here](https://github.com/GillMacedo/writecut/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22).

### How pull requests work

1. **Open a PR.** Fork the repo, work on a branch, and keep it to one change. Write a title that says what changes for users, because it becomes the changelog line: `feat:` goes under Added and `fix:` under Fixed.
2. **Automatic check.** Code changes need tests, and `make test` must pass. Changes over 30 lines need a linked open issue (`Closes #<number>`), and a PR can have at most 800 changed lines. If something is missing, a comment tells you what to fix.
3. **Review.** Claude reviews each PR automatically. Code PRs also get a security review and are tested in a sandbox. The review then merges the PR or asks for changes, and a small problem may become a follow-up issue instead. A PR with no new commit 14 days after a change request is closed, and you can reopen it. PRs that change CI, agent settings, npm or Python dependencies, vendored code or build files can't be merged this way, and a comment says so. The same goes for anything the security review doesn't clear.
4. **Release.** A merge that changes what users install becomes a new version within about two hours, with a GitHub Release and, if the project has one, its npm package. Docs and CI changes wait for the next release.

## AI disclosure

This project was largely generated with Claude Code and reviewed by its maintainer.

## About me

I'm Giulliano Macedo, and I build developer tools at GoTech Solutions. Follow along or get in touch:

- GitHub: [GillMacedo](https://github.com/GillMacedo)
- LinkedIn: [giulliano](https://www.linkedin.com/in/giulliano/)
- X: [@giumacedo](https://x.com/giumacedo)

If `writecut` saved you some prompts, a star helps others find it.

---

Built by [Giulliano Macedo](https://github.com/GillMacedo), GoTech Solutions · [LinkedIn](https://www.linkedin.com/in/giulliano/) · [X](https://x.com/giumacedo)
