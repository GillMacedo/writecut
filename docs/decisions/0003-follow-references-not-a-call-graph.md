# 3. Follow references, not a call graph

Status: accepted, 2026-12-15

Handlers reach a server through muxes, routers from any framework, route tables, middleware and struct fields. A call graph from `ServeHTTP` misses most of these, because the calls go through interfaces and function values. writecut instead treats everything reachable from a server's `Handler` by reference as served by it: a variable leads to what it is assigned and to the arguments of method calls on it. This over-approximates, so parameters are matched to the call that passes them, one level deep, which keeps servers that share middleware apart. Findings name the server and the handler so a person can check.
