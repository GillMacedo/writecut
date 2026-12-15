# 4. Unknown is never clean

Status: accepted, 2026-12-15

A tool that prints "No streaming handler is cut" for a module it couldn't read is worse than no tool. writecut exits 3 with no result when a file doesn't parse, doesn't type-check or doesn't end with a newline, when go.mod has no go line, when modules are missing, when nothing imports net/http, or when it finds no `http.Server` and no `http.TimeoutHandler` in the module's code, since then it hasn't checked anything. A WriteTimeout it can't evaluate is treated as not 0 and listed as a NOTE, so it can only add findings, never hide them.
