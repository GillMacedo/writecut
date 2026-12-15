# 2. Show every kind with a real server

Status: accepted, 2026-12-15

What a WriteTimeout does to a response is easy to get wrong from reading docs. A first guess was that websockets and `net/http/pprof` are cut too; a test with a real server showed that net/http clears deadlines on `Hijack`, and that pprof in Go 1.27.4 extends its own deadline. So a kind is only reported after an example module's own test starts the real server, or the real library, with a short WriteTimeout and shows what the client gets. The MCP go-sdk is vendored in `examples/mcp` for this reason.
