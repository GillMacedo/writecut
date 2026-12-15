---
name: checking-write-timeouts
description: Finds Go HTTP handlers that a server WriteTimeout or http.TimeoutHandler cuts off. Use when the user asks why a Go service's server-sent events (SSE) stream, NDJSON or chunked response, LLM token stream, reverse-proxied stream or MCP Streamable HTTP or SSE session ends after a fixed number of seconds, why clients see "unexpected EOF", "INTERNAL_ERROR", "transfer closed with outstanding read data remaining" or a truncated body, why a slow MCP tool call fails with "rejected by transport ... EOF", why Flush fails under TimeoutHandler, or asks for a review of Go code or a pull request that sets http.Server WriteTimeout, adds http.TimeoutHandler, or adds a streaming handler, httputil.ReverseProxy or an MCP go-sdk HTTP handler.
---

# Checking Go handlers that a WriteTimeout cuts off

`http.Server.WriteTimeout` is a deadline for the whole response, counted from when the request was read. It isn't reset by writes or flushes. So a handler that streams (server-sent events, flushed NDJSON, a proxied LLM stream) is cut when it passes, and the client sees the stream end early: `unexpected EOF` on HTTP/1.1, `INTERNAL_ERROR` on HTTP/2. The MCP go-sdk's Streamable HTTP handler answers each tool call inside the request, so a tool call that runs longer fails, and its SSE handler loses the whole session. `http.TimeoutHandler` buffers the response, so `Flush` fails under it. Security checklists ask for a WriteTimeout, so these appear when a team hardens its servers.

## Run the tool

From the module directory, or with directories as arguments:

    sh "${CLAUDE_PLUGIN_ROOT}/scripts/run.sh" path/to/module

It runs `go list` (never downloading anything) and type-checks the module from source. It doesn't build or run the code. If dependencies are missing, it says so: run `go mod download` and try again only if the user agrees. Add `-json` for structured output. Test files aren't read.

Exit codes: 0 done, 1 with `-fail` when there are findings, 2 bad usage, 3 the input can't be trusted. With exit 3, show the user the reason (a file that doesn't parse or type-check, a cut-off go.mod, missing modules, no net/http use, no `http.Server` or `TimeoutHandler` in the module's code, or servers whose handlers it can't follow) and stop. Never report a clean result from an exit 3 run.

## Read the result

- `STREAM`: a handler that calls `Flush` in a loop, calls a function that flushes in a loop, or sets `Content-Type: text/event-stream` and flushes, served by an `http.Server` with a WriteTimeout, with no `SetWriteDeadline` call on the way.
- `PROXY`: an `httputil.ReverseProxy` behind such a server. It matters when the upstream streams or answers slowly (LLM APIs, event streams).
- `MCP`: the go-sdk's `NewStreamableHTTPHandler` or `NewSSEHandler` behind such a server.
- `TIMEOUTHANDLER`: a streaming handler wrapped in `http.TimeoutHandler`.
- `NOTE`: a WriteTimeout set from a variable or config, which writecut treats as not 0, or a server whose handler leads to no code writecut can read, so nothing it serves was checked. Say so to the user.

## Then

1. For each finding, open the handler and the server line, and say how long the stream can run against the timeout.
2. Suggest the fix that keeps the server's timeout for everything else: `http.NewResponseController(w).SetWriteDeadline(time.Time{})` at the start of the streaming handler, or a later deadline moved forward before each write. For a proxy or an MCP handler, a small wrapper handler that does the same before calling it. Or serve streams from a second server without a WriteTimeout.
3. To confirm, write a test that starts the server with a short WriteTimeout and reads the whole stream, or run the service and time when the stream ends.

## Don't

- Don't edit the code unless the user asks.
- Don't say the service is safe because writecut found nothing. It sees `http.Server` values built in the module's own code, follows handlers through variables, fields, parameters and calls, and misses servers built by frameworks (gin's `Run`, echo, fiber), streaming done inside libraries it doesn't know, and large downloads with `io.Copy` or `http.ServeContent`.
- Don't add `SetWriteDeadline` to a websocket handler: net/http clears the deadline when a connection is hijacked, so writecut doesn't report those.
