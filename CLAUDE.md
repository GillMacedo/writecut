# writecut

Claude Code skill and Go CLI that reads a Go module's source and reports HTTP handlers that stream (server-sent events, flushed chunks, `httputil.ReverseProxy`, MCP go-sdk Streamable HTTP and SSE handlers) behind an `http.Server` whose `WriteTimeout` cuts them off, and streaming handlers wrapped in `http.TimeoutHandler`.

## Architecture
`plugin/scripts/` holds the tool, standard library only, built by `run.sh` or `go run ./plugin/scripts`. `load.go` runs `go list -e -json -deps ./...` with `GOPROXY=off`, parses every package and type-checks it from source with `go/types`; only packages of the module that reach net/http keep function bodies. It also refuses input that can't be trusted. `analyze.go` walks each function body once: Flush calls (and whether they are in a loop), `SetWriteDeadline` calls, event-stream headers, the calls it makes, what each variable, field and parameter is assigned or registered with, `http.Server` literals and field assignments, `http.TimeoutHandler` calls and DefaultServeMux registrations. `check.go` walks from each server's handler to the functions and library handlers it reaches and builds the findings. `main.go` has flags, exit codes and text output. `plugin/skills/checking-write-timeouts/SKILL.md` tells Claude how to use it. See `docs/architecture.md`.

## Commands
- `make test`: gofmt, vet, unit tests and integration tests in `tests/` (with `-race`)
- `make lint`: plugin and marketplace validation
- `make demo`: run on the examples

## Conventions
- Standard library only. The tool never builds, runs or downloads the code it checks; `go list` runs with `GOPROXY=off` and `GOTOOLCHAIN=local`.
- Every finding kind is shown with a real server first. The example modules' own tests start the servers with a short WriteTimeout and show the cut, and `examples/healthy` must read every stream whole and stay quiet.
- A library handler is added to `sinkFor` only after a test with the real library shows the cut.
- Unknown is never clean: a file that doesn't parse or type-check, a go.mod without a go line, missing modules, no net/http, or no `http.Server` and no `TimeoutHandler` exits 3 with no result. Every new input needs tests for empty, garbage, cut-off and build-log versions.
- Exit codes are part of the interface: 0, 1 with `-fail`, 2 usage, 3 untrusted.

## Do and don't
- Do say in each message what the client sees and how to fix it.
- Don't claim a finding on a real project in the README without checking it by hand.

## Definition of done
`make test` and `make lint` pass, and `ROADMAP.md`, `CHANGELOG.md` and docs are updated when relevant.
