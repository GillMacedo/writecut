# Architecture

    DIR --> load.go: go list -e -json -deps ./... (GOPROXY=off, GOTOOLCHAIN=local)
                     package errors, cut go.mod, missing modules --> exit 3
                     parse every file; type-check every package from source with go/types
                     (only module packages that reach net/http keep function bodies)
                     parse or type errors in the module or a non-standard dependency --> exit 3
        --> analyze.go: one walk per function body and package-level declaration
                     Flush calls (in a loop or not), SetWriteDeadline calls,
                     Content-Type: text/event-stream, module calls (in a loop or not)
                     edges: what each variable, field and parameter holds or has registered on it
                     http.Server literals, WriteTimeout and Handler assignments,
                     aliases of one server (union-find), TimeoutHandler calls,
                     http.Handle and http.HandleFunc registrations
        --> check.go: for each server with a WriteTimeout that isn't the constant 0,
                     a walk from its Handler (or DefaultServeMux) over the edges;
                     for each TimeoutHandler, a walk from its handler
                     findings: streaming functions and library handlers reached
                     with no SetWriteDeadline on the way
        --> main.go: counts, findings, notes, exit codes

- **Nodes and edges.** A node is a function, a function literal, a variable, a struct field, a parameter or a type. A function leads to everything its body refers to. A variable or field leads to what is assigned to it, what is set in a struct literal, and the arguments of method calls on it, so `mux.HandleFunc("GET /events", h)` makes `mux` lead to `h` with the route `GET /events`. A value of a type with a `ServeHTTP` method leads to that method.
- **Parameters.** A call to a module function makes each parameter lead to its argument, and a variable passed in lead to the parameter, both tagged with the call. When the walk enters a function through a call, its parameters only lead to that call's arguments. This keeps two servers that share a logging middleware apart.
- **Streaming.** A function streams if it calls `http.Flusher.Flush` or `ResponseController.Flush` inside a loop, calls a module function that flushes (directly or through its callees) inside a loop, or sets `Content-Type: text/event-stream` and flushes.
- **Lifting the deadline.** A function lifts it if it or a function it calls calls `SetWriteDeadline` on an `http.ResponseController` or on an interface the `ResponseWriter` is asserted to. Everything the walk reaches through such a function, or through an expression that calls one (`mux.Handle("/x", long(h))`), counts as handled.
- **Where a finding points.** At the last function on the way with the shape `func(http.ResponseWriter, *http.Request)`, or at the first streaming function when there is none, so a helper shared by several handlers is reported once per handler.
- **Library handlers.** `sinkFor` lists the ones checked with a real server: `httputil.ReverseProxy` and `NewSingleHostReverseProxy`, and the MCP go-sdk's Streamable HTTP and SSE handlers.
- **DefaultServeMux.** A server with no `Handler` (or `nil`) uses registrations made with `http.Handle` and `http.HandleFunc` in packages that a main package linking the server's package also links.
- **Exit codes.** 0 done, 1 with `-fail` when there are findings, 2 usage, 3 any input that can't be trusted.

Key choices are in `decisions/`.
