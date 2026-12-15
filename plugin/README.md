# writecut plugin

This plugin adds the `checking-write-timeouts` skill to Claude Code. When you ask why a Go service's SSE or streamed response ends after a fixed number of seconds, why a slow MCP tool call fails with EOF, or ask for a review of code that sets `WriteTimeout`, adds `http.TimeoutHandler` or adds a streaming handler, Claude runs the bundled `scripts/run.sh`, which builds writecut from the Go files next to it. writecut reads and type-checks the module's source, without running it, and reports streaming handlers behind a server whose WriteTimeout cuts them. It needs Go 1.22 or newer and the module's dependencies in the module cache. See the repository README for examples and limits.

Install it with:

    claude plugin marketplace add GillMacedo/writecut
    claude plugin install writecut@writecut-marketplace
