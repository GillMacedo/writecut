package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"sort"
	"strings"
	"time"
)

// Finding is one handler that a WriteTimeout or a TimeoutHandler cuts.
type Finding struct {
	Kind string `json:"kind"`
	File string `json:"file"`
	Line int    `json:"line"`
	// Handler is the function that streams, or the library call that
	// creates the handler.
	Handler string `json:"handler"`
	Route   string `json:"route,omitempty"`
	// Evidence says why it is a long response, with its position.
	Evidence string `json:"evidence"`
	// Server is where the http.Server or http.TimeoutHandler is.
	Server  string `json:"server"`
	Timeout string `json:"timeout"`
	Message string `json:"message"`
}

// sink is a library handler that holds a response open.
type sink struct {
	kind     string
	name     string
	evidence string
}

const goSDK = "github.com/modelcontextprotocol/go-sdk"

// sinkFor returns the library handler obj names, if it is one writecut
// knows holds responses open. Each one was checked with a real server and a
// WriteTimeout shorter than the response.
func sinkFor(obj any) *sink {
	o, ok := obj.(types.Object)
	if !ok || o.Pkg() == nil {
		return nil
	}
	path, name := o.Pkg().Path(), o.Name()
	if f, ok := o.(*types.Func); ok {
		if sig, _ := f.Type().(*types.Signature); sig != nil && sig.Recv() != nil {
			n := namedOf(sig.Recv().Type())
			if n == nil || n.Obj().Pkg() == nil || f.Name() != "ServeHTTP" {
				return nil
			}
			path, name = n.Obj().Pkg().Path(), n.Obj().Name()
		}
	}
	switch {
	case path == "net/http/httputil" && (name == "ReverseProxy" || name == "NewSingleHostReverseProxy"):
		return &sink{kind: "PROXY", name: "httputil." + name,
			evidence: "httputil.ReverseProxy copies the upstream response while it streams"}
	case strings.HasPrefix(path, goSDK) && strings.HasSuffix(path, "/mcp") &&
		(name == "NewStreamableHTTPHandler" || name == "StreamableHTTPHandler"):
		return &sink{kind: "MCP", name: "mcp." + name,
			evidence: "A tool call that runs longer than that fails on the client (\"rejected by transport: ... EOF\" with the go-sdk client)"}
	case strings.HasPrefix(path, goSDK) && strings.HasSuffix(path, "/mcp") &&
		(name == "NewSSEHandler" || name == "SSEHandler"):
		return &sink{kind: "MCP", name: "mcp." + name,
			evidence: "Each session's event stream is closed once it has been open that long, and every later call in the session fails (\"connection closed: ... EOF\" with the go-sdk client)"}
	}
	return nil
}

// flushes reports whether fn, or a module function it calls, calls Flush.
func (a *analyzer) flushes(fn *fnInfo) (token.Pos, bool) {
	if fn.flushDone {
		return fn.flushAt, fn.flushAt != token.NoPos
	}
	if fn.flushing {
		return token.NoPos, false
	}
	fn.flushing = true
	if len(fn.flushes) > 0 {
		fn.flushAt = fn.flushes[0]
	} else {
		for _, c := range fn.calls {
			if callee := a.funcs[c.fn]; callee != nil {
				if _, ok := a.flushes(callee); ok {
					fn.flushAt = c.pos
					break
				}
			}
		}
	}
	fn.flushing = false
	fn.flushDone = true
	return fn.flushAt, fn.flushAt != token.NoPos
}

// streams returns why fn writes a long response, or "" if it doesn't look
// like it does: Flush inside a loop, a call inside a loop to a function
// that flushes, or an event stream that it flushes.
func (a *analyzer) streams(fn *fnInfo) (string, token.Pos) {
	if len(fn.loopFlushes) > 0 {
		return "calls Flush inside a loop", fn.loopFlushes[0]
	}
	for _, c := range fn.loopCalls {
		if callee := a.funcs[c.fn]; callee != nil {
			if _, ok := a.flushes(callee); ok {
				return "calls " + callee.name + ", which flushes, inside a loop", c.pos
			}
		}
	}
	if fn.eventStream != token.NoPos {
		if _, ok := a.flushes(fn); ok {
			return "sets Content-Type: text/event-stream and flushes", fn.eventStream
		}
	}
	return "", token.NoPos
}

// extends reports whether fn, or a module function it calls, calls
// SetWriteDeadline on the response.
func (a *analyzer) extends(fn *fnInfo, seen map[*fnInfo]bool) bool {
	if fn.extends != token.NoPos {
		return true
	}
	if seen[fn] {
		return false
	}
	seen[fn] = true
	for _, c := range fn.calls {
		if callee := a.funcs[c.fn]; callee != nil && a.extends(callee, seen) {
			return true
		}
	}
	return false
}

func (a *analyzer) edgeExtends(e edge) bool {
	for _, w := range e.wraps {
		if fn := a.funcs[w]; fn != nil && a.extends(fn, map[*fnInfo]bool{}) {
			return true
		}
	}
	return false
}

// state is one step of the walk from a server's handler.
type state struct {
	node any
	ext  bool
	// site is the call that bound the parameters of siteFn, so a parameter
	// of siteFn only leads to the argument of that call.
	site   *ast.CallExpr
	siteFn any
	// entry is the handler function the walk entered last from a mux,
	// variable or root.
	entry *fnInfo
	// stream is the first function on the way that streams, if any.
	stream *fnInfo
}

type hit struct {
	fn       *fnInfo
	entry    *fnInfo
	sink     *sink
	pos      token.Pos
	route    string
	evidence string
	evPos    token.Pos
}

// reach walks from the edges of a server's handler and returns the
// streaming functions and library handlers it reaches without a deadline
// extension on the way.
func (a *analyzer) reach(roots []edge) ([]hit, int) {
	visited := 0
	type item struct {
		st    state
		route string
		pos   token.Pos
	}
	seen := map[state]bool{}
	var queue []item
	var cur token.Pos
	push := func(st state, route string) {
		if seen[st] {
			return
		}
		seen[st] = true
		queue = append(queue, item{st, route, cur})
	}
	for _, e := range roots {
		cur = e.pos
		push(a.next(state{}, e, false), e.route)
	}
	var hits []hit
	found := map[any]bool{}
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		st := it.st
		if s := sinkFor(st.node); s != nil {
			// One finding per library handler family and route.
			key := s.kind + "|" + s.name + "|" + it.route
			if s.kind == "PROXY" {
				key = s.kind + "|" + it.route
			}
			if !st.ext && !found[key] {
				found[key] = true
				hits = append(hits, hit{sink: s, route: it.route, pos: it.pos})
			}
			continue
		}
		if fn := a.funcs[st.node]; fn != nil {
			visited++
			// The entry is the last function on the way that has the shape
			// of an HTTP handler, or the first function when none has.
			entry := st.entry
			if entry == nil || a.isHandler(fn) {
				entry = fn
			}
			ext := st.ext || a.extends(fn, map[*fnInfo]bool{})
			stream := st.stream
			if !ext {
				if why, pos := a.streams(fn); why != "" {
					// Report at the handler when the walk came through one,
					// else at the first streaming function on the way.
					at := entry
					if !a.isHandler(at) {
						at = fn
						if stream != nil {
							at = stream
						}
					}
					if stream == nil {
						stream = fn
					}
					if !found[at] {
						found[at] = true
						hits = append(hits, hit{fn: fn, entry: at, route: it.route, evidence: why, evPos: pos})
					}
				}
			}
			for _, e := range fn.refs {
				cur = e.pos
				nst := a.next(st, e, ext)
				if _, ok := a.funcs[nst.node]; ok {
					nst.entry = entry
					nst.stream = stream
				}
				push(nst, firstNonEmpty(e.route, it.route))
			}
			continue
		}
		// A variable, field or parameter: it leads to what it holds.
		v, _ := st.node.(*types.Var)
		owner := a.owner[v]
		for _, e := range a.edges[st.node] {
			if v != nil && owner != nil && st.siteFn == owner && st.site != nil && e.site != nil && e.site != st.site {
				continue
			}
			cur = e.pos
			nst := a.next(st, e, st.ext)
			push(nst, firstNonEmpty(e.route, it.route))
		}
		// A value whose type has a ServeHTTP method serves through it.
		if tn, ok := st.node.(*types.TypeName); ok {
			if m := serveHTTP(tn.Type()); m != nil {
				cur = it.pos
				push(state{node: m, ext: st.ext}, it.route)
			}
		}
	}
	return hits, visited
}

// isHandler reports whether fn is func(http.ResponseWriter, *http.Request)
// or a ServeHTTP method.
func (a *analyzer) isHandler(fn *fnInfo) bool {
	var t types.Type
	switch k := fn.key.(type) {
	case *types.Func:
		t = k.Type()
	case *ast.FuncLit:
		t = fn.pkg.Info.TypeOf(k)
	}
	sig, _ := t.(*types.Signature)
	if sig == nil || sig.Params().Len() != 2 || sig.Results().Len() != 0 {
		return false
	}
	w := namedOf(sig.Params().At(0).Type())
	r := namedOf(sig.Params().At(1).Type())
	return w != nil && r != nil && w.Obj().Pkg() != nil && w.Obj().Pkg().Path() == "net/http" &&
		w.Obj().Name() == "ResponseWriter" && r.Obj().Pkg() != nil && r.Obj().Pkg().Path() == "net/http" && r.Obj().Name() == "Request"
}

// next returns the state for following e from st.
func (a *analyzer) next(st state, e edge, ext bool) state {
	ns := state{node: e.to, ext: ext || a.edgeExtends(e)}
	if v, ok := e.to.(*types.Var); ok {
		if owner := a.owner[v]; owner != nil {
			if owner == st.siteFn {
				ns.site, ns.siteFn = st.site, st.siteFn
			} else if e.site != nil && a.callFn[e.site] == owner {
				ns.site, ns.siteFn = e.site, owner
			}
		}
		return ns
	}
	if _, ok := e.to.(*ast.FuncLit); ok {
		ns.site, ns.siteFn = st.site, st.siteFn
		return ns
	}
	if e.site != nil && a.callFn[e.site] == e.to {
		ns.site, ns.siteFn = e.site, e.to
	}
	return ns
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// formatTimeout describes a WriteTimeout expression.
func (a *analyzer) formatTimeout(p *Package, e ast.Expr) (string, bool) {
	v, ok := timeoutValue(p, e)
	if !ok {
		return "set at run time from " + a.exprString(e), true
	}
	if v <= 0 {
		return "", false
	}
	return time.Duration(v).String(), true
}

func (a *analyzer) exprString(e ast.Expr) string {
	if e == nil {
		return ""
	}
	start := a.prog.Fset.Position(e.Pos())
	end := a.prog.Fset.Position(e.End())
	src := a.prog.src[start.Filename]
	if src != nil && start.Offset >= 0 && end.Offset <= len(src) && start.Offset < end.Offset {
		return strings.Join(strings.Fields(string(src[start.Offset:end.Offset])), " ")
	}
	return "an expression"
}

func (a *analyzer) pos(pos token.Pos) (string, int) {
	position := a.prog.Fset.Position(pos)
	return relPath(position.Filename), position.Line
}

func (a *analyzer) where(pos token.Pos) string {
	f, l := a.pos(pos)
	return fmt.Sprintf("%s:%d", f, l)
}

type summary struct {
	// unfollowed lists servers whose handler leads to no function of the
	// module and no known library handler.
	unfollowed []string
	servers    int
	cutting    int
	thandlers  int
	streaming  int
}

// check returns the findings for every server with a WriteTimeout and every
// TimeoutHandler.
func (a *analyzer) check() ([]Finding, summary) {
	var sum summary
	sum.servers = len(a.servers)
	for _, fn := range a.funcs {
		if why, _ := a.streams(fn); why != "" {
			sum.streaming++
		}
	}
	var out []Finding
	seen := map[string]bool{}
	add := func(f Finding) {
		k := f.Kind + "|" + f.File + ":" + itoa(f.Line) + "|" + f.Server
		if !seen[k] {
			seen[k] = true
			out = append(out, f)
		}
	}
	for _, s := range a.servers {
		p := s.timeoutPkg
		if p == nil {
			continue
		}
		timeout, cuts := a.formatTimeout(p, s.timeout)
		if !cuts {
			continue
		}
		sum.cutting++
		roots := s.handler
		if !s.handlerSet {
			roots = a.defaultMuxRoots(s)
		}
		serverAt := a.where(s.pos)
		hits, visited := a.reach(roots)
		if visited == 0 && len(hits) == 0 {
			sum.unfollowed = append(sum.unfollowed, serverAt)
		}
		for _, h := range hits {
			add(a.finding(h, serverAt, timeout, false))
		}
	}
	for _, t := range a.thandles {
		sum.thandlers++
		timeout, _ := a.formatTimeout(t.pkg, t.timeout)
		at := a.where(t.pos)
		hits, _ := a.reach(t.handler)
		for _, h := range hits {
			if h.fn == nil {
				// Library handlers under a TimeoutHandler weren't tested.
				continue
			}
			add(a.finding(h, at, timeout, true))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.File != y.File {
			return x.File < y.File
		}
		if x.Line != y.Line {
			return x.Line < y.Line
		}
		return x.Server < y.Server
	})
	return out, sum
}

// defaultMuxRoots returns the registrations on http.DefaultServeMux that
// can share a binary with s: those in packages that a main package linking
// s's package also links. When no main package links it, all of them.
func (a *analyzer) defaultMuxRoots(s *server) []edge {
	var allowed map[string]bool
	for _, b := range a.prog.Binaries {
		deps := map[string]bool{b.Path: true}
		for _, d := range b.list.Deps {
			deps[d] = true
		}
		if s.pkg != nil && deps[s.pkg.Path] {
			if allowed == nil {
				allowed = map[string]bool{}
			}
			for d := range deps {
				allowed[d] = true
			}
		}
	}
	var roots []edge
	for _, r := range a.defaultMux {
		if allowed == nil || allowed[r.pkg.Path] {
			roots = append(roots, r.edge)
		}
	}
	for _, p := range a.prog.Pkgs {
		if p.Path == "net/http" && p.Types != nil {
			if obj := p.Types.Scope().Lookup("DefaultServeMux"); obj != nil {
				roots = append(roots, edge{to: obj})
			}
		}
	}
	return roots
}

func (a *analyzer) finding(h hit, serverAt, timeout string, th bool) Finding {
	f := Finding{Server: serverAt, Timeout: timeout, Route: h.route}
	if h.sink != nil {
		f.Kind = h.sink.kind
		f.Handler = h.sink.name
		f.Evidence = h.sink.evidence
		f.File, f.Line = a.pos(h.pos)
	} else {
		f.Kind = "STREAM"
		f.Handler = h.entry.name
		f.File, f.Line = a.pos(h.entry.pos)
		if h.entry == h.fn {
			f.Evidence = h.evidence + " (" + a.where(h.evPos) + ")"
		} else {
			f.Evidence = "it calls " + h.fn.name + ", which " + h.evidence + " (" + a.where(h.evPos) + ")"
			h.evidence = "reaches " + h.fn.name + ", which " + h.evidence
		}
	}
	if th {
		f.Kind = "TIMEOUTHANDLER"
		f.Message = fmt.Sprintf("%s %s, and it runs under the http.TimeoutHandler at %s. TimeoutHandler buffers the whole response, so Flush fails (http.ErrNotSupported from ResponseController, a failed http.Flusher type assertion) and the client gets nothing until the handler returns, or a 503 after %s.", f.Handler, h.evidence, serverAt, timeout)
		return f
	}
	// has is "has a WriteTimeout of 15s" or "sets WriteTimeout from cfg.X".
	has := "has a WriteTimeout of " + timeout
	when := "after " + timeout
	if strings.HasPrefix(timeout, "set at run time from ") {
		has = "sets WriteTimeout from " + strings.TrimPrefix(timeout, "set at run time from ") + ", which isn't a constant"
		when = "once that time passes (unless it is 0)"
	}
	switch f.Kind {
	case "STREAM":
		f.Message = fmt.Sprintf("%s %s, and the http.Server at %s %s. The connection is closed %s, counted from when the request was read, so the client sees the stream end early (unexpected EOF on HTTP/1.1, INTERNAL_ERROR on HTTP/2). Fix: call http.NewResponseController(w).SetWriteDeadline(time.Time{}) at the start of the handler, or move a later deadline forward before each write.", f.Handler, h.evidence, serverAt, has, when)
	case "PROXY":
		f.Message = fmt.Sprintf("%s serves through the http.Server at %s, which %s. A proxied response that is still streaming %s is cut, and the client gets a truncated body. Fix: wrap the proxy in a handler that calls http.NewResponseController(w).SetWriteDeadline(time.Time{}) before proxy.ServeHTTP, or serve it from a server without a WriteTimeout.", f.Handler, serverAt, has, when)
	case "MCP":
		f.Message = fmt.Sprintf("%s serves through the http.Server at %s, which %s. %s. Fix: wrap the handler in one that calls http.NewResponseController(w).SetWriteDeadline(time.Time{}), or serve MCP from a server without a WriteTimeout.", f.Handler, serverAt, has, h.sink.evidence)
	}
	return f
}
