package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goMod = "module example.com/m\n\ngo 1.22\n"

// module writes files into a new temporary module and returns its path.
func module(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if _, ok := files["go.mod"]; !ok {
		files["go.mod"] = goMod
	}
	for name, src := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runJSON(t *testing.T, args ...string) (*report, int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(append([]string{"-json"}, args...), &out, &errb)
	rep := new(report)
	if err := json.Unmarshal(out.Bytes(), rep); err != nil {
		t.Fatalf("output is not JSON (exit %d): %v\n%s\n%s", code, err, out.String(), errb.String())
	}
	return rep, code, out.String()
}

func kinds(rep *report) []string {
	var out []string
	for _, f := range rep.Findings {
		out = append(out, f.Kind+" "+f.Handler)
	}
	return out
}

// main wraps the body of a main package with the imports most tests use.
func mainGo(body string) string {
	return `package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

var (
	_ = fmt.Sprint
	_ = io.EOF
	_ = httputil.NewSingleHostReverseProxy
	_ = url.Parse
	_ = time.Second
)

` + body
}

const sse = `
func sse(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	for i := 0; i < 10; i++ {
		fmt.Fprintf(w, "data: %d\n\n", i)
		w.(http.Flusher).Flush()
		time.Sleep(time.Second)
	}
}
`

func TestFindings(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"direct flush in loop", sse + `
func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /events", sse)
	srv := &http.Server{Handler: mux, WriteTimeout: 10 * time.Second}
	srv.ListenAndServe()
}
`, []string{"STREAM sse"}},
		{"helper that flushes, called in a loop", `
func send(w http.ResponseWriter, i int) {
	fmt.Fprintf(w, "%d\n", i)
	http.NewResponseController(w).Flush()
}
func export(w http.ResponseWriter, r *http.Request) {
	for i := 0; i < 10; i++ {
		send(w, i)
	}
}
func main() {
	srv := http.Server{Handler: http.HandlerFunc(export), WriteTimeout: time.Minute}
	srv.ListenAndServe()
}
`, []string{"STREAM export"}},
		{"event stream with one flush in a callee", `
func flush(w http.ResponseWriter) { w.(http.Flusher).Flush() }
func events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("content-type", "text/event-stream; charset=utf-8")
	flush(w)
	<-r.Context().Done()
}
func main() {
	srv := &http.Server{Handler: http.HandlerFunc(events), WriteTimeout: time.Minute}
	srv.ListenAndServe()
}
`, []string{"STREAM events"}},
		{"assignments and a method handler", `
type api struct{ mux *http.ServeMux }
func (a *api) stream(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	for {
		if _, err := io.WriteString(w, "x"); err != nil {
			return
		}
		rc.Flush()
	}
}
func (a *api) routes() {
	a.mux.HandleFunc("/stream", a.stream)
}
func main() {
	a := &api{mux: http.NewServeMux()}
	a.routes()
	var srv http.Server
	srv.Handler = a.mux
	srv.WriteTimeout = 30 * time.Second
	srv.ListenAndServe()
}
`, []string{"STREAM (*api).stream"}},
		{"default mux", sse + `
func main() {
	http.HandleFunc("/events", sse)
	srv := &http.Server{Addr: ":8080", WriteTimeout: time.Second}
	srv.ListenAndServe()
}
`, []string{"STREAM sse"}},
		{"Handler: nil uses the default mux", sse + `
func main() {
	http.HandleFunc("/events", sse)
	srv := &http.Server{Handler: nil, WriteTimeout: time.Second}
	srv.ListenAndServe()
}
`, []string{"STREAM sse"}},
		{"handler set through another name for the server", sse + `
type event struct{ Server *http.Server }
func serve(e *event) { e.Server.Handler = http.HandlerFunc(sse) }
func main() {
	server := &http.Server{WriteTimeout: 5 * time.Minute}
	e := &event{Server: server}
	serve(e)
	server.ListenAndServe()
}
`, []string{"STREAM sse"}},
		{"timeout set in a function the server is passed to", sse + `
func harden(s *http.Server) { s.WriteTimeout = 30 * time.Second }
func main() {
	srv := &http.Server{Handler: http.HandlerFunc(sse)}
	harden(srv)
	srv.ListenAndServe()
}
`, []string{"STREAM sse"}},
		{"reverse proxy", `
func main() {
	u, _ := url.Parse("http://upstream")
	mux := http.NewServeMux()
	mux.Handle("/v1/", httputil.NewSingleHostReverseProxy(u))
	srv := &http.Server{Handler: mux, WriteTimeout: time.Minute}
	srv.ListenAndServe()
}
`, []string{"PROXY httputil.NewSingleHostReverseProxy"}},
		{"reverse proxy literal", `
func main() {
	p := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {}}
	srv := &http.Server{Handler: p, WriteTimeout: time.Minute}
	srv.ListenAndServe()
}
`, []string{"PROXY httputil.ReverseProxy"}},
		{"timeout handler", sse + `
func main() {
	h := http.TimeoutHandler(http.HandlerFunc(sse), time.Minute, "slow")
	http.ListenAndServe(":8080", h)
}
`, []string{"TIMEOUTHANDLER sse"}},
		{"route table", sse + `
type route struct {
	pattern string
	h       http.HandlerFunc
}
func routes() []route { return []route{{"GET /a", sse}} }
func main() {
	mux := http.NewServeMux()
	for _, r := range routes() {
		mux.HandleFunc(r.pattern, r.h)
	}
	srv := &http.Server{Handler: mux, WriteTimeout: time.Minute}
	srv.ListenAndServe()
}
`, []string{"STREAM sse"}},
		{"timeout from a variable", sse + `
func main() {
	d := 30 * time.Second
	srv := &http.Server{Handler: http.HandlerFunc(sse), WriteTimeout: d}
	srv.ListenAndServe()
}
`, []string{"STREAM sse"}},
		{"framework writer that embeds http.Flusher", `
type Writer interface {
	http.ResponseWriter
	http.Flusher
}
type Context struct{ Writer Writer }
type Engine struct{ h []func(*Context) }
func (e *Engine) GET(p string, h func(*Context)) { e.h = append(e.h, h) }
func (e *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {}
func stream(c *Context) {
	for i := 0; i < 3; i++ {
		c.Writer.Flush()
	}
}
func main() {
	e := &Engine{}
	e.GET("/s", stream)
	srv := &http.Server{Handler: e, WriteTimeout: time.Minute}
	srv.ListenAndServe()
}
`, []string{"STREAM stream"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := module(t, map[string]string{"main.go": mainGo(c.body)})
			rep, code, out := runJSON(t, "-fail", dir)
			got := kinds(rep)
			if strings.Join(got, "|") != strings.Join(c.want, "|") {
				t.Fatalf("got %q, want %q\n%s", got, c.want, out)
			}
			if code != exitFindings {
				t.Fatalf("exit %d with -fail and findings, want 1", code)
			}
		})
	}
}

func TestQuiet(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"no WriteTimeout", sse + `
func main() {
	srv := &http.Server{Handler: http.HandlerFunc(sse), ReadHeaderTimeout: time.Second}
	srv.ListenAndServe()
}
`},
		{"WriteTimeout 0", sse + `
func main() {
	srv := &http.Server{Handler: http.HandlerFunc(sse), WriteTimeout: 0}
	srv.ListenAndServe()
}
`},
		{"lifts the deadline", `
func sse(w http.ResponseWriter, r *http.Request) {
	http.NewResponseController(w).SetWriteDeadline(time.Time{})
	for i := 0; i < 10; i++ {
		w.(http.Flusher).Flush()
	}
}
func main() {
	srv := &http.Server{Handler: http.HandlerFunc(sse), WriteTimeout: time.Second}
	srv.ListenAndServe()
}
`},
		{"lifts the deadline through an interface", `
func sse(w http.ResponseWriter, r *http.Request) {
	if d, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok {
		d.SetWriteDeadline(time.Time{})
	}
	for i := 0; i < 10; i++ {
		w.(http.Flusher).Flush()
	}
}
func main() {
	srv := &http.Server{Handler: http.HandlerFunc(sse), WriteTimeout: time.Second}
	srv.ListenAndServe()
}
`},
		{"middleware lifts the deadline", sse + `
func long(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NewResponseController(w).SetWriteDeadline(time.Time{})
		h.ServeHTTP(w, r)
	})
}
func main() {
	mux := http.NewServeMux()
	mux.Handle("/events", long(http.HandlerFunc(sse)))
	srv := &http.Server{Handler: mux, WriteTimeout: time.Second}
	srv.ListenAndServe()
}
`},
		{"proxy wrapped by a lifting handler", `
func main() {
	u, _ := url.Parse("http://upstream")
	p := httputil.NewSingleHostReverseProxy(u)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NewResponseController(w).SetWriteDeadline(time.Time{})
		p.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: h, WriteTimeout: time.Second}
	srv.ListenAndServe()
}
`},
		{"one flush is not a stream", `
func poll(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(200)
	w.(http.Flusher).Flush()
	io.WriteString(w, "done")
}
func main() {
	srv := &http.Server{Handler: http.HandlerFunc(poll), WriteTimeout: time.Second}
	srv.ListenAndServe()
}
`},
		{"hijacked connection", `
func ws(w http.ResponseWriter, r *http.Request) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	for i := 0; i < 10; i++ {
		conn.SetWriteDeadline(time.Now().Add(time.Second))
		fmt.Fprintf(conn, "%d", i)
	}
}
func main() {
	srv := &http.Server{Handler: http.HandlerFunc(ws), WriteTimeout: time.Second}
	srv.ListenAndServe()
}
`},
		{"stream on the server without a timeout, shared middleware", sse + `
func logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next.ServeHTTP(w, r) })
}
func ok(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }
func main() {
	api := http.NewServeMux()
	api.HandleFunc("/ok", ok)
	streams := http.NewServeMux()
	streams.HandleFunc("/events", sse)
	a := &http.Server{Handler: logged(api), WriteTimeout: time.Second}
	s := &http.Server{Handler: logged(streams)}
	go s.ListenAndServe()
	a.ListenAndServe()
}
`},
		{"timeout handler around a quick handler", `
func quick(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }
func main() {
	http.ListenAndServe(":8080", http.TimeoutHandler(http.HandlerFunc(quick), time.Second, "slow"))
}
`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := module(t, map[string]string{"main.go": mainGo(c.body)})
			rep, code, out := runJSON(t, "-fail", dir)
			if len(rep.Findings) != 0 || code != exitOK {
				t.Fatalf("exit %d, findings %q, want none\n%s", code, kinds(rep), out)
			}
		})
	}
}

func TestRuntimeTimeoutNote(t *testing.T) {
	dir := module(t, map[string]string{"main.go": mainGo(sse + `
type config struct{ Write time.Duration }
func newServer(c config) *http.Server {
	return &http.Server{Handler: http.HandlerFunc(sse), WriteTimeout: c.Write}
}
func main() { newServer(config{Write: time.Minute}).ListenAndServe() }
`)})
	rep, _, out := runJSON(t, dir)
	if len(rep.Findings) != 1 || !strings.Contains(rep.Findings[0].Timeout, "c.Write") || len(rep.Notes) != 1 {
		t.Fatalf("want one finding with the c.Write expression and a note\n%s", out)
	}
	if !strings.Contains(rep.Findings[0].Message, "isn't a constant") {
		t.Fatalf("message %q doesn't say the timeout isn't a constant", rep.Findings[0].Message)
	}
}

func TestTextOutput(t *testing.T) {
	dir := module(t, map[string]string{"main.go": mainGo(sse + `
func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /events", sse)
	srv := &http.Server{Handler: mux, WriteTimeout: 15 * time.Second}
	srv.ListenAndServe()
}
`)})
	var out, errb bytes.Buffer
	code := run([]string{dir}, &out, &errb)
	if code != exitOK {
		t.Fatalf("exit %d without -fail, want 0\n%s%s", code, out.String(), errb.String())
	}
	for _, want := range []string{"1 problem.", "STREAM ", `"GET /events"`, "WriteTimeout of 15s", "SetWriteDeadline(time.Time{})", "Evidence: calls Flush inside a loop"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

// TestUntrusted checks that input writecut can't read never gives a result,
// with or without -fail.
func TestUntrusted(t *testing.T) {
	good := mainGo(sse + `
func main() {
	srv := &http.Server{Handler: http.HandlerFunc(sse), WriteTimeout: time.Second}
	srv.ListenAndServe()
}
`)
	buildLog := "# example.com/m\n./main.go:12:2: undefined: foo\nFAIL\texample.com/m [build failed]\n"
	garbage := "\x00\x01\x02\xff\xfe garbage \x89PNG\r\n"
	cases := map[string]func(t *testing.T) string{
		"missing path":    func(t *testing.T) string { return filepath.Join(t.TempDir(), "nope") },
		"empty directory": func(t *testing.T) string { return t.TempDir() },
		"file that isn't Go": func(t *testing.T) string {
			p := filepath.Join(t.TempDir(), "build.log")
			os.WriteFile(p, []byte(buildLog), 0o644)
			return p
		},
		"empty Go file":   func(t *testing.T) string { return module(t, map[string]string{"main.go": ""}) },
		"garbage Go file": func(t *testing.T) string { return module(t, map[string]string{"main.go": garbage}) },
		"build log as Go": func(t *testing.T) string { return module(t, map[string]string{"main.go": buildLog}) },
		"half a Go file":  func(t *testing.T) string { return module(t, map[string]string{"main.go": good[:len(good)/2]}) },
		"cut at a line end": func(t *testing.T) string {
			return module(t, map[string]string{"main.go": good[:strings.LastIndex(good[:len(good)-40], "\n")+1]})
		},
		"no final newline": func(t *testing.T) string {
			return module(t, map[string]string{"main.go": strings.TrimSuffix(good, "\n")})
		},
		"type error": func(t *testing.T) string {
			return module(t, map[string]string{"main.go": strings.Replace(good, "srv.ListenAndServe()", "srv.ListenAndServe(undefinedName)", 1)})
		},
		"empty go.mod":   func(t *testing.T) string { return module(t, map[string]string{"main.go": good, "go.mod": ""}) },
		"garbage go.mod": func(t *testing.T) string { return module(t, map[string]string{"main.go": good, "go.mod": garbage}) },
		"go.mod without go": func(t *testing.T) string {
			return module(t, map[string]string{"main.go": good, "go.mod": "module example.com/m\n"})
		},
		"build log as go.mod": func(t *testing.T) string { return module(t, map[string]string{"main.go": good, "go.mod": buildLog}) },
		"missing module": func(t *testing.T) string {
			return module(t, map[string]string{
				"go.mod":  goMod + "\nrequire example.com/missing v1.0.0\n",
				"main.go": strings.Replace(good, `"time"`, "\"time\"\n\t_ \"example.com/missing\"", 1),
			})
		},
		"no net/http": func(t *testing.T) string {
			return module(t, map[string]string{"main.go": "package main\n\nfunc main() {}\n"})
		},
		"server whose handler can't be followed": func(t *testing.T) string {
			return module(t, map[string]string{"main.go": "package main\n\nimport (\n\t\"net/http\"\n\t\"net/http/pprof\"\n\t\"time\"\n)\n\nfunc main() {\n\tsrv := &http.Server{Handler: http.HandlerFunc(pprof.Index), WriteTimeout: time.Second}\n\tsrv.ListenAndServe()\n}\n"})
		},
		"no server": func(t *testing.T) string {
			return module(t, map[string]string{"main.go": mainGo(sse + "\nfunc main() { http.HandleFunc(\"/\", sse) }\n")})
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			dir := mk(t)
			for _, args := range [][]string{{dir}, {"-fail", dir}} {
				rep, code, out := runJSON(t, args...)
				if code != exitUntrusted || len(rep.Untrusted) == 0 || len(rep.Findings) != 0 {
					t.Fatalf("%v: exit %d, untrusted %q, want exit 3 with a reason\n%s", args, code, rep.Untrusted, out)
				}
				var text, errb bytes.Buffer
				if c := run(args, &text, &errb); c != exitUntrusted || !strings.Contains(text.String(), "No result") || strings.Contains(text.String(), "No streaming handler is cut") {
					t.Fatalf("%v: text exit %d:\n%s", args, c, text.String())
				}
			}
		})
	}
}

func TestUsage(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"-nope"}, &out, &errb); code != exitUsage {
		t.Fatalf("exit %d for a bad flag, want 2", code)
	}
	out.Reset()
	if code := run([]string{"-version"}, &out, &errb); code != exitOK || out.String() != "writecut "+version+"\n" {
		t.Fatalf("-version: %d %q", code, out.String())
	}
}
