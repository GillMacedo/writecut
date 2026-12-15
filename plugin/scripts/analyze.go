package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

// An edge says that whatever a node can serve, it may serve through to.
// Nodes are types.Object values (functions, variables, fields, parameters,
// type names) and *ast.FuncLit values.
type edge struct {
	to  any
	pos token.Pos
	// route is the constant pattern of the registration call the edge comes
	// from, such as "GET /events", or "".
	route string
	// wraps lists the module functions called in the expression the edge
	// comes from, such as withDeadline in mux.Handle("/x", withDeadline(h)).
	// If one of them extends the write deadline, so does the edge.
	wraps []any
	// site is the call that binds a parameter to an argument, or the call
	// through which a function is reached.
	site *ast.CallExpr
}

// fnInfo is what one function body (declaration or literal) does.
type fnInfo struct {
	key  any
	name string
	pos  token.Pos
	pkg  *Package
	// flushes are Flush calls on an http.Flusher or http.ResponseController.
	flushes []token.Pos
	// loopFlushes are the ones inside a for or range loop.
	loopFlushes []token.Pos
	// loopCalls are module functions called inside a loop.
	loopCalls []callSite
	// calls are module functions called anywhere in the body.
	calls []callSite
	// eventStream is where the body sets Content-Type: text/event-stream.
	eventStream token.Pos
	// extends is where the body calls SetWriteDeadline on a
	// ResponseController or the ResponseWriter.
	extends token.Pos
	refs    []edge

	flushDone, flushing bool
	flushAt             token.Pos
}

// muxReg is a registration on http.DefaultServeMux and its package.
type muxReg struct {
	edge
	pkg *Package
}

type callSite struct {
	fn  any
	pos token.Pos
}

// server is one http.Server value, from a composite literal or from
// assignments to the fields of a variable.
type server struct {
	pos        token.Pos
	key        types.Object
	pkg        *Package
	timeout    ast.Expr
	timeoutPkg *Package
	handler    []edge
	handlerSet bool
	timeoutPos token.Pos
}

// timeoutHandler is one http.TimeoutHandler call.
type timeoutHandler struct {
	pos     token.Pos
	pkg     *Package
	timeout ast.Expr
	handler []edge
}

type analyzer struct {
	prog     *Program
	funcs    map[any]*fnInfo
	decls    map[*types.Func]bool
	edges    map[any][]edge
	servers  []*server
	thandles []*timeoutHandler
	// defaultMux holds registrations made with http.Handle and
	// http.HandleFunc.
	defaultMux []muxReg
	litServer  map[*ast.CompositeLit]*server
	// parent joins variables and fields that hold the same http.Server.
	parent map[types.Object]types.Object
	// sets are assignments to WriteTimeout and Handler, applied after the
	// walk, when every alias is known.
	sets []fieldSet
	// owner maps each parameter of a module function to the function.
	owner map[*types.Var]any
	// callFn maps calls of module functions to the function.
	callFn map[*ast.CallExpr]any
}

func newAnalyzer(prog *Program) *analyzer {
	return &analyzer{
		prog:      prog,
		funcs:     map[any]*fnInfo{},
		decls:     map[*types.Func]bool{},
		edges:     map[any][]edge{},
		litServer: map[*ast.CompositeLit]*server{},
		parent:    map[types.Object]types.Object{},
		owner:     map[*types.Var]any{},
		callFn:    map[*ast.CallExpr]any{},
	}
}

func (a *analyzer) analyzed() []*Package {
	var out []*Package
	for _, p := range a.prog.Pkgs {
		if p.Full && p.Info != nil {
			out = append(out, p)
		}
	}
	return out
}

// collect walks every function body and package-level declaration of the
// module packages that reach net/http.
func (a *analyzer) collect() {
	pkgs := a.analyzed()
	for _, p := range pkgs {
		for _, f := range p.Files {
			for _, d := range f.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok {
					if obj, ok := p.Info.Defs[fd.Name].(*types.Func); ok && fd.Body != nil {
						a.decls[obj] = true
					}
				}
			}
		}
	}
	for _, p := range pkgs {
		for _, f := range p.Files {
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					obj, _ := p.Info.Defs[d.Name].(*types.Func)
					if obj == nil || d.Body == nil {
						continue
					}
					fn := &fnInfo{key: obj, name: funcName(obj), pos: d.Pos(), pkg: p}
					a.funcs[obj] = fn
					a.own(obj.Type(), obj)
					a.walkBody(p, fn, d.Body)
				case *ast.GenDecl:
					// Package-level variables: walked as a function with no
					// name, so their assignments and literals are recorded.
					fn := &fnInfo{key: d, name: "package " + p.Types.Name(), pos: d.Pos(), pkg: p}
					a.walkBody(p, fn, d)
				}
			}
		}
	}
	a.resolveServers()
}

func (a *analyzer) own(t types.Type, key any) {
	sig, _ := t.(*types.Signature)
	if sig == nil {
		return
	}
	for i := 0; i < sig.Params().Len(); i++ {
		a.owner[sig.Params().At(i)] = key
	}
}

func funcName(obj *types.Func) string {
	sig, _ := obj.Type().(*types.Signature)
	if sig != nil && sig.Recv() != nil {
		t := sig.Recv().Type()
		ptr := ""
		if pt, ok := t.(*types.Pointer); ok {
			t = pt.Elem()
			ptr = "*"
		}
		if n, ok := t.(*types.Named); ok {
			return "(" + ptr + n.Obj().Name() + ")." + obj.Name()
		}
	}
	return obj.Name()
}

// walkBody records what one body does. Function literals inside it become
// their own fnInfo, referenced from this one.
func (a *analyzer) walkBody(p *Package, fn *fnInfo, body ast.Node) {
	var stack []ast.Node
	loops := 0
	sites := map[*ast.Ident]*ast.CallExpr{}
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			switch top.(type) {
			case *ast.ForStmt, *ast.RangeStmt:
				loops--
			}
			return false
		}
		if lit, ok := n.(*ast.FuncLit); ok && n != body {
			name := "func literal in " + fn.name
			if strings.HasPrefix(fn.name, "func literal in ") {
				name = fn.name
			}
			sub := &fnInfo{key: lit, name: name, pos: lit.Pos(), pkg: p}
			a.funcs[lit] = sub
			a.own(p.Info.TypeOf(lit), lit)
			a.walkBody(p, sub, lit.Body)
			fn.refs = append(fn.refs, edge{to: lit, pos: lit.Pos()})
			if loops > 0 {
				fn.loopCalls = append(fn.loopCalls, callSite{lit, lit.Pos()})
			}
			fn.calls = append(fn.calls, callSite{lit, lit.Pos()})
			return false
		}
		stack = append(stack, n)
		switch n := n.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			loops++
		case *ast.Ident:
			if obj := p.Info.Uses[n]; obj != nil {
				if e, ok := a.objEdge(obj, n.Pos()); ok {
					e.site = sites[n]
					fn.refs = append(fn.refs, e)
				}
			}
		case *ast.CompositeLit:
			a.compositeLit(p, fn, n)
			if t := p.Info.TypeOf(n); t != nil {
				if m := serveHTTP(t); m != nil {
					fn.refs = append(fn.refs, edge{to: m, pos: n.Pos()})
				}
			}
		case *ast.AssignStmt:
			a.assign(p, n)
		case *ast.ValueSpec:
			for i, name := range n.Names {
				obj := p.Info.Defs[name]
				if obj == nil {
					continue
				}
				switch {
				case len(n.Values) == len(n.Names):
					a.flow(p, obj, n.Values[i], "")
				case len(n.Values) == 1:
					a.flow(p, obj, n.Values[0], "")
				}
			}
		case *ast.CallExpr:
			if id := funIdent(n); id != nil {
				sites[id] = n
			}
			a.call(p, fn, n, loops > 0)
		}
		return true
	})
}

// funIdent returns the identifier that names the called function.
func funIdent(call *ast.CallExpr) *ast.Ident {
	switch fun := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		return fun
	case *ast.SelectorExpr:
		return fun.Sel
	case *ast.IndexExpr:
		return funIdent(&ast.CallExpr{Fun: fun.X})
	case *ast.IndexListExpr:
		return funIdent(&ast.CallExpr{Fun: fun.X})
	}
	return nil
}

// objEdge returns an edge to obj when obj is something that can lead to a
// handler: a function, a variable or field, or a type name.
func (a *analyzer) objEdge(obj types.Object, pos token.Pos) (edge, bool) {
	switch obj.(type) {
	case *types.Func, *types.Var, *types.TypeName:
		return edge{to: obj, pos: pos}, true
	}
	return edge{}, false
}

// refsOf returns edges to everything expr refers to. Function literals are
// edges to the literal; their bodies are walked separately.
func (a *analyzer) refsOf(p *Package, expr ast.Node, route string) []edge {
	var out []edge
	var wraps []any
	sites := map[*ast.Ident]*ast.CallExpr{}
	ast.Inspect(expr, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			out = append(out, edge{to: n, pos: n.Pos(), route: route})
			return false
		case *ast.Ident:
			if obj := p.Info.Uses[n]; obj != nil {
				if e, ok := a.objEdge(obj, n.Pos()); ok {
					e.route = route
					e.site = sites[n]
					out = append(out, e)
				}
			}
		case *ast.CompositeLit:
			if t := p.Info.TypeOf(n); t != nil {
				if tn := namedOf(t); tn != nil {
					out = append(out, edge{to: tn.Obj(), pos: n.Pos(), route: route})
					if m := serveHTTP(t); m != nil {
						out = append(out, edge{to: m, pos: n.Pos(), route: route})
					}
				}
			}
		case *ast.CallExpr:
			if id := funIdent(n); id != nil {
				sites[id] = n
			}
			if f := a.callee(p, n); f != nil && a.decls[f] {
				wraps = append(wraps, f)
			} else if lit, ok := ast.Unparen(n.Fun).(*ast.FuncLit); ok {
				wraps = append(wraps, lit)
			}
		}
		return true
	})
	if len(wraps) > 0 {
		for i := range out {
			out[i].wraps = wraps
		}
	}
	return out
}

func namedOf(t types.Type) *types.Named {
	t = types.Unalias(t)
	if pt, ok := t.(*types.Pointer); ok {
		t = pt.Elem()
	}
	n, _ := t.(*types.Named)
	return n
}

// serveHTTP returns the ServeHTTP method of t or *t, if it has one.
func serveHTTP(t types.Type) *types.Func {
	if _, ok := t.(*types.Pointer); !ok {
		t = types.NewPointer(t)
	}
	obj, _, _ := types.LookupFieldOrMethod(t, true, nil, "ServeHTTP")
	f, _ := obj.(*types.Func)
	return f
}

// callee returns the function or method a call calls, if static.
func (a *analyzer) callee(p *Package, call *ast.CallExpr) *types.Func {
	switch fun := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		f, _ := p.Info.Uses[fun].(*types.Func)
		return f
	case *ast.SelectorExpr:
		if sel := p.Info.Selections[fun]; sel != nil {
			f, _ := sel.Obj().(*types.Func)
			return f
		}
		f, _ := p.Info.Uses[fun.Sel].(*types.Func)
		return f
	case *ast.IndexExpr:
		return a.callee(p, &ast.CallExpr{Fun: fun.X})
	case *ast.IndexListExpr:
		return a.callee(p, &ast.CallExpr{Fun: fun.X})
	}
	return nil
}

// rootObj returns the variable or field an expression such as mux, s.mux
// or (*s).mux names.
func rootObj(p *Package, e ast.Expr) types.Object {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		if obj, ok := p.Info.Uses[e].(*types.Var); ok {
			return obj
		}
		if obj, ok := p.Info.Defs[e].(*types.Var); ok {
			return obj
		}
	case *ast.SelectorExpr:
		if sel := p.Info.Selections[e]; sel != nil {
			if v, ok := sel.Obj().(*types.Var); ok {
				return v
			}
			return nil
		}
		if obj, ok := p.Info.Uses[e.Sel].(*types.Var); ok {
			return obj
		}
	case *ast.StarExpr:
		return rootObj(p, e.X)
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return rootObj(p, e.X)
		}
	}
	return nil
}

// flow records that obj holds whatever expr refers to.
func (a *analyzer) flow(p *Package, obj types.Object, expr ast.Expr, route string) {
	a.edges[obj] = append(a.edges[obj], a.refsOf(p, expr, route)...)
	a.aliasServer(p, obj, expr)
	if lit := serverLit(p, expr); lit != nil {
		if s := a.serverOf(p, lit); s.key == nil {
			s.key = obj
		}
	}
}

func (a *analyzer) assign(p *Package, n *ast.AssignStmt) {
	for i, lhs := range n.Lhs {
		var rhs ast.Expr
		switch {
		case len(n.Rhs) == len(n.Lhs):
			rhs = n.Rhs[i]
		case len(n.Rhs) == 1:
			rhs = n.Rhs[0]
		default:
			continue
		}
		// srv.WriteTimeout = ... and srv.Handler = ... on an http.Server.
		if sel, ok := ast.Unparen(lhs).(*ast.SelectorExpr); ok && isHTTPServer(p.Info.TypeOf(sel.X)) {
			if key := rootObj(p, sel.X); key != nil && (sel.Sel.Name == "WriteTimeout" || sel.Sel.Name == "Handler") {
				a.sets = append(a.sets, fieldSet{key: key, field: sel.Sel.Name, expr: rhs, pkg: p, pos: n.Pos()})
			}
		}
		if obj := rootObj(p, lhs); obj != nil {
			a.flow(p, obj, rhs, "")
		}
	}
}

type fieldSet struct {
	key   types.Object
	field string
	expr  ast.Expr
	pkg   *Package
	pos   token.Pos
}

func (a *analyzer) find(o types.Object) types.Object {
	for {
		p, ok := a.parent[o]
		if !ok || p == o {
			return o
		}
		o = p
	}
}

func (a *analyzer) union(x, y types.Object) {
	rx, ry := a.find(x), a.find(y)
	if rx != ry {
		a.parent[rx] = ry
	}
}

// aliasServer joins obj with the variable or field expr names, when expr
// is an http.Server value or pointer.
func (a *analyzer) aliasServer(p *Package, obj types.Object, expr ast.Expr) {
	if !isHTTPServer(p.Info.TypeOf(expr)) {
		return
	}
	if lit := serverLit(p, expr); lit != nil {
		return
	}
	if other := rootObj(p, expr); other != nil && other != obj {
		a.union(obj, other)
	}
}

// resolveServers applies the WriteTimeout and Handler assignments to the
// server each variable or field holds, after the walk.
func (a *analyzer) resolveServers() {
	roots := map[types.Object]*server{}
	for _, s := range a.servers {
		if s.key != nil {
			r := a.find(s.key)
			if roots[r] == nil {
				roots[r] = s
			}
		}
	}
	for _, fs := range a.sets {
		r := a.find(fs.key)
		s := roots[r]
		if s == nil {
			s = &server{pos: fs.pos, key: fs.key, pkg: fs.pkg}
			roots[r] = s
			a.servers = append(a.servers, s)
		}
		switch fs.field {
		case "WriteTimeout":
			s.timeout, s.timeoutPkg, s.timeoutPos = fs.expr, fs.pkg, fs.pos
		case "Handler":
			if !isNil(fs.pkg, fs.expr) {
				s.handler = append(s.handler, a.refsOf(fs.pkg, fs.expr, "")...)
				s.handlerSet = true
			}
		}
	}
}

func isHTTPServer(t types.Type) bool {
	n := namedOf(t)
	return n != nil && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "net/http" && n.Obj().Name() == "Server"
}

func serverLit(p *Package, e ast.Expr) *ast.CompositeLit {
	e = ast.Unparen(e)
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		e = ast.Unparen(u.X)
	}
	lit, ok := e.(*ast.CompositeLit)
	if !ok || !isHTTPServer(p.Info.TypeOf(lit)) {
		return nil
	}
	return lit
}

// serverOf returns the server for an http.Server composite literal,
// recording it the first time.
func (a *analyzer) serverOf(p *Package, lit *ast.CompositeLit) *server {
	if s := a.litServer[lit]; s != nil {
		return s
	}
	s := &server{pos: lit.Pos(), pkg: p}
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		k, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		switch k.Name {
		case "WriteTimeout":
			s.timeout, s.timeoutPkg, s.timeoutPos = kv.Value, p, kv.Pos()
		case "Handler":
			if !isNil(p, kv.Value) {
				s.handler = a.refsOf(p, kv.Value, "")
				s.handlerSet = true
			}
		}
	}
	a.litServer[lit] = s
	a.servers = append(a.servers, s)
	return s
}

func (a *analyzer) compositeLit(p *Package, fn *fnInfo, lit *ast.CompositeLit) {
	t := p.Info.TypeOf(lit)
	if isHTTPServer(t) {
		a.serverOf(p, lit)
	}
	// Struct fields set in a literal hold what they are set to. The fields
	// of http.Server are kept per server above instead.
	if st, ok := under(t).(*types.Struct); ok && !isHTTPServer(t) {
		for i, el := range lit.Elts {
			var field *types.Var
			var val ast.Expr
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				if k, ok := kv.Key.(*ast.Ident); ok {
					field, _ = p.Info.Uses[k].(*types.Var)
				}
				val = kv.Value
			} else if i < st.NumFields() {
				field, val = st.Field(i), el
			}
			if field != nil && val != nil {
				a.edges[field] = append(a.edges[field], a.refsOf(p, val, "")...)
				a.aliasServer(p, field, val)
				if sl := serverLit(p, val); sl != nil {
					if s := a.serverOf(p, sl); s.key == nil {
						s.key = field
					}
				}
			}
		}
	}
}

func under(t types.Type) types.Type {
	if t == nil {
		return nil
	}
	if pt, ok := t.(*types.Pointer); ok {
		t = pt.Elem()
	}
	return t.Underlying()
}

func (a *analyzer) call(p *Package, fn *fnInfo, call *ast.CallExpr, inLoop bool) {
	f := a.callee(p, call)
	if lit, ok := ast.Unparen(call.Fun).(*ast.FuncLit); ok {
		a.callFn[call] = lit
		fn.calls = append(fn.calls, callSite{lit, call.Pos()})
		if inLoop {
			fn.loopCalls = append(fn.loopCalls, callSite{lit, call.Pos()})
		}
	}
	if f == nil {
		return
	}
	if a.decls[f] {
		a.callFn[call] = f
		fn.calls = append(fn.calls, callSite{f, call.Pos()})
		if inLoop {
			fn.loopCalls = append(fn.loopCalls, callSite{f, call.Pos()})
		}
	}
	pkgPath := ""
	if f.Pkg() != nil {
		pkgPath = f.Pkg().Path()
	}
	sig, _ := f.Type().(*types.Signature)
	recv := ""
	if sig != nil && sig.Recv() != nil {
		if n := namedOf(sig.Recv().Type()); n != nil {
			recv = n.Obj().Name()
		}
	}

	switch {
	case pkgPath == "net/http" && f.Name() == "Flush" && (recv == "Flusher" || recv == "ResponseController"):
		fn.flushes = append(fn.flushes, call.Pos())
		if inLoop {
			fn.loopFlushes = append(fn.loopFlushes, call.Pos())
		}
	case f.Name() == "SetWriteDeadline" && extendsWriter(sig):
		if fn.extends == token.NoPos {
			fn.extends = call.Pos()
		}
	case pkgPath == "net/http" && recv == "Header" && f.Name() == "Set" && len(call.Args) == 2:
		if isConst(p, call.Args[0], "content-type") && constContains(p, call.Args[1], "text/event-stream") {
			fn.eventStream = call.Pos()
		}
	case pkgPath == "net/http" && recv == "" && (f.Name() == "Handle" || f.Name() == "HandleFunc") && len(call.Args) == 2:
		for _, e := range a.refsOf(p, call.Args[1], constString(p, call.Args[0])) {
			a.defaultMux = append(a.defaultMux, muxReg{e, p})
		}
		return
	case pkgPath == "net/http" && recv == "" && f.Name() == "TimeoutHandler" && len(call.Args) == 3:
		a.thandles = append(a.thandles, &timeoutHandler{pos: call.Pos(), pkg: p, timeout: call.Args[1], handler: a.refsOf(p, call.Args[0], "")})
	}

	// x.Method(args): x may hold what is passed, as with mux.Handle("/x", h)
	// or r.Get("/x", h). The first constant string argument is the route.
	if sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok && sig != nil && sig.Recv() != nil {
		if obj := rootObj(p, sel.X); obj != nil {
			route := ""
			if len(call.Args) > 0 {
				route = constString(p, call.Args[0])
			}
			for _, arg := range call.Args {
				a.edges[obj] = append(a.edges[obj], a.refsOf(p, arg, route)...)
			}
		}
	}
	// f(args) for a module function: its parameters hold the arguments, and
	// a variable passed in may get what the function adds to the parameter.
	if a.decls[f] && sig != nil {
		params := sig.Params()
		for i, arg := range call.Args {
			if params.Len() == 0 {
				break
			}
			pi := i
			if pi >= params.Len() {
				if !sig.Variadic() {
					break
				}
				pi = params.Len() - 1
			}
			param := params.At(pi)
			for _, e := range a.refsOf(p, arg, "") {
				e.site = call
				a.edges[param] = append(a.edges[param], e)
			}
			if obj := rootObj(p, arg); obj != nil {
				a.edges[obj] = append(a.edges[obj], edge{to: param, pos: arg.Pos(), site: call})
			}
			a.aliasServer(p, param, arg)
			if sl := serverLit(p, arg); sl != nil {
				if s := a.serverOf(p, sl); s.key == nil {
					s.key = param
				}
			}
		}
	}
}

// extendsWriter reports whether a SetWriteDeadline method belongs to an
// http.ResponseController or to an interface the ResponseWriter is asserted
// to, rather than to a net.Conn after Hijack.
func extendsWriter(sig *types.Signature) bool {
	if sig == nil || sig.Recv() == nil {
		return false
	}
	t := sig.Recv().Type()
	if n := namedOf(t); n != nil && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "net/http" && n.Obj().Name() == "ResponseController" {
		return true
	}
	if it, ok := t.Underlying().(*types.Interface); ok {
		for i := 0; i < it.NumMethods(); i++ {
			if it.Method(i).Name() == "Read" {
				return false
			}
		}
		if n := namedOf(t); n != nil && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "net" {
			return false
		}
		return true
	}
	return false
}

func constString(p *Package, e ast.Expr) string {
	tv, ok := p.Info.Types[e]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return ""
	}
	return constant.StringVal(tv.Value)
}

func isConst(p *Package, e ast.Expr, lower string) bool {
	return strings.ToLower(constString(p, e)) == lower
}

func constContains(p *Package, e ast.Expr, sub string) bool {
	return strings.Contains(strings.ToLower(constString(p, e)), sub)
}

// timeoutValue returns the constant value of a WriteTimeout expression, and
// whether it is constant.
func timeoutValue(p *Package, e ast.Expr) (int64, bool) {
	if e == nil {
		return 0, true
	}
	tv, ok := p.Info.Types[e]
	if !ok || tv.Value == nil {
		return 0, false
	}
	v, exact := constant.Int64Val(constant.ToInt(tv.Value))
	if !exact {
		return 0, false
	}
	return v, true
}

func itoa(n int) string { return strconv.Itoa(n) }

// isNil reports whether e is the untyped nil, which makes a server use
// http.DefaultServeMux.
func isNil(p *Package, e ast.Expr) bool {
	tv, ok := p.Info.Types[e]
	return ok && tv.IsNil()
}
