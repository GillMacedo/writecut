# Changelog

All notable changes are documented here, in [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) format. This project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2026-12-15
### Added
- Reads a Go module with `go list` and `go/types`, without building or running it, and finds every `http.Server` with a `WriteTimeout` (in a literal or assigned later, through other names for the same server) and every `http.TimeoutHandler`
- Follows each server's handler through muxes, `http.DefaultServeMux`, middleware, variables, struct fields, parameters (matched to the call that passes them), method values and calls
- `STREAM` for handlers that flush in a loop, call a flushing function in a loop, or send `text/event-stream` and flush, with no `SetWriteDeadline` on the way
- `PROXY` for `httputil.ReverseProxy`, and `MCP` for the MCP go-sdk's `NewStreamableHTTPHandler` and `NewSSEHandler`, each checked with a real server
- `TIMEOUTHANDLER` for streaming handlers wrapped in `http.TimeoutHandler`
- Exit code 3 for input that can't be trusted: files that don't parse, type-check or end with a newline, a go.mod without a go line, missing modules, no net/http, or no server
- `-fail` and `-json` options
- Claude Code plugin with the `checking-write-timeouts` skill
