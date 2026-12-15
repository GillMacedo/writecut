# Roadmap

## Next
- Streaming through gin (`Context.Stream`, `Context.SSEvent`) and echo (`Response.Flush`), checked with the real libraries
- mark3labs/mcp-go's Streamable HTTP and SSE servers, checked with the real library
- Report `net/http/pprof` on a server whose WriteTimeout is 30s or less when the module's Go version answers 400 "profile duration exceeds server's WriteTimeout"
- A Markdown output for pull request comments, listing only findings in changed lines

## Later
- Long downloads with `io.Copy`, `http.ServeContent` and `http.FileServer` behind a short WriteTimeout, as an opt-in kind
- Servers that frameworks build, such as echo's `e.Server` and fiber's config
- An option to read `_test.go` files
