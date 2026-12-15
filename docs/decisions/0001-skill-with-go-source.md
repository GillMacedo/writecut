# 1. A skill with Go source, not an MCP server

Status: accepted, 2026-12-15

writecut answers one question about a module and prints text an agent can read. A skill that runs a bundled script does that, so it needs no server, no npm package and no per-platform binaries. The script is Go because only `go/types` can follow method values, embedded interfaces and struct fields reliably, and Go is already installed wherever the code being checked builds. `run.sh` builds it from the plugin folder with the standard library only.
