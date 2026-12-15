// Command writecut reads a Go module's source and reports HTTP handlers
// that stream (server-sent events, flushed chunks, reverse proxies, MCP
// Streamable HTTP) behind an http.Server whose WriteTimeout cuts them off,
// and streaming handlers wrapped in http.TimeoutHandler.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const version = "0.1.0"

const (
	exitOK        = 0
	exitFindings  = 1
	exitUsage     = 2
	exitUntrusted = 3
)

type report struct {
	Version string   `json:"version"`
	Dirs    []string `json:"dirs"`
	// Packages counts the module's packages, Analyzed those that reach
	// net/http and were read with their function bodies.
	Packages int `json:"packages"`
	Analyzed int `json:"analyzed"`
	// Servers counts http.Server values, Cutting those with a WriteTimeout
	// that isn't the constant 0.
	Servers         int       `json:"servers"`
	Cutting         int       `json:"serversWithWriteTimeout"`
	TimeoutHandlers int       `json:"timeoutHandlers"`
	Streaming       int       `json:"streamingFunctions"`
	Findings        []Finding `json:"findings"`
	Notes           []string  `json:"notes"`
	Untrusted       []string  `json:"untrusted,omitempty"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("writecut", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fail := fs.Bool("fail", false, "exit 1 when there are findings")
	asJSON := fs.Bool("json", false, "print JSON")
	showVersion := fs.Bool("version", false, "print the version")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: writecut [-fail] [-json] [DIR ...]")
		fmt.Fprintln(stderr, "Checks the Go packages under each DIR (default .) for streaming HTTP handlers that a WriteTimeout or TimeoutHandler cuts off.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *showVersion {
		fmt.Fprintln(stdout, "writecut", version)
		return exitOK
	}
	dirs := fs.Args()
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	for i, d := range dirs {
		d = strings.TrimSuffix(d, "/...")
		if d == "" || d == "." || d == "./" {
			d = "."
		}
		if strings.HasSuffix(d, ".go") {
			if st, err := os.Stat(d); err == nil && !st.IsDir() {
				d = filepath.Dir(d)
			}
		}
		dirs[i] = d
	}
	rep := &report{Version: version, Dirs: dirs, Findings: []Finding{}, Notes: []string{}}
	untrusted := func(reasons []string) int {
		rep.Untrusted = reasons
		rep.Findings = []Finding{}
		if *asJSON {
			writeJSON(stdout, rep)
		} else {
			fmt.Fprintf(stdout, "writecut: can't check %s. No result:\n", quoteAll(dirs))
			for _, r := range reasons {
				fmt.Fprintf(stdout, "  %s\n", r)
			}
		}
		return exitUntrusted
	}

	for _, d := range dirs {
		prog, err := Load(d)
		if err != nil {
			return untrusted([]string{err.Error()})
		}
		if len(prog.Untrusted) > 0 {
			return untrusted(prog.Untrusted)
		}
		for _, p := range prog.Pkgs {
			if p.Main {
				rep.Packages++
			}
			if p.Full {
				rep.Analyzed++
			}
		}
		if rep.Analyzed == 0 {
			return untrusted([]string{"no package of the module imports net/http, so there is nothing to check"})
		}
		findings, sum, a, perr := analyzeProgram(prog)
		if perr != "" {
			return untrusted([]string{perr})
		}
		if sum.cutting > 0 && len(sum.unfollowed) == sum.cutting && sum.thandlers == 0 {
			return untrusted([]string{fmt.Sprintf("the handler of every http.Server with a WriteTimeout (%s) leads to no function of the module and no handler writecut knows, so nothing they serve was checked", strings.Join(sum.unfollowed, ", "))})
		}
		for _, at := range sum.unfollowed {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%s: this server's handler leads to no function of the module and no handler writecut knows, so nothing it serves was checked", at))
		}
		if sum.servers == 0 && sum.thandlers == 0 {
			return untrusted([]string{fmt.Sprintf("found no http.Server and no http.TimeoutHandler in the code of %q, so there is nothing to check (servers that a library or framework builds aren't seen)", d)})
		}
		rep.Servers += sum.servers
		rep.Cutting += sum.cutting
		rep.TimeoutHandlers += sum.thandlers
		rep.Streaming += sum.streaming
		rep.Findings = append(rep.Findings, findings...)
		for _, s := range a.servers {
			if s.timeoutPkg == nil {
				continue
			}
			if t, cuts := a.formatTimeout(s.timeoutPkg, s.timeout); cuts && strings.HasPrefix(t, "set at run time") {
				rep.Notes = append(rep.Notes, fmt.Sprintf("%s: the WriteTimeout is %s, so writecut treats it as not 0", a.where(s.timeoutPos), t))
			}
		}
	}
	if *asJSON {
		writeJSON(stdout, rep)
	} else {
		printText(stdout, rep)
	}
	if *fail && len(rep.Findings) > 0 {
		return exitFindings
	}
	return exitOK
}

// analyzeProgram runs the analysis. A panic becomes a reason not to trust
// the result instead of a crash that a script could mistake for success.
func analyzeProgram(prog *Program) (findings []Finding, sum summary, a *analyzer, perr string) {
	defer func() {
		if r := recover(); r != nil {
			perr = fmt.Sprintf("writecut hit an internal error, so there is no result (please report it): %v", r)
		}
	}()
	a = newAnalyzer(prog)
	a.collect()
	findings, sum = a.check()
	return findings, sum, a, ""
}

func writeJSON(w io.Writer, rep *report) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(rep)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func printText(w io.Writer, rep *report) {
	head := fmt.Sprintf("writecut: %s, %s read. Found %s, %s with a WriteTimeout, %s and %s.",
		plural(rep.Packages, "package in the module", "packages in the module"),
		plural(rep.Analyzed, "that uses net/http", "that use net/http"),
		plural(rep.Servers, "http.Server", "http.Servers"),
		fmt.Sprint(rep.Cutting),
		plural(rep.TimeoutHandlers, "http.TimeoutHandler", "http.TimeoutHandlers"),
		plural(rep.Streaming, "function that streams", "functions that stream"))
	switch {
	case rep.Cutting == 0 && rep.TimeoutHandlers == 0:
		head += " None of the servers has a WriteTimeout, so none of them cuts a response."
	case len(rep.Findings) == 0:
		head += " No streaming handler is cut."
	default:
		head += " " + plural(len(rep.Findings), "problem.", "problems.")
	}
	fmt.Fprintln(w, wrap(head, 80, ""))
	for _, f := range rep.Findings {
		fmt.Fprintln(w)
		line := fmt.Sprintf("%s  %s:%d  %s", f.Kind, f.File, f.Line, f.Handler)
		if f.Route != "" {
			line += fmt.Sprintf("  %q", f.Route)
		}
		fmt.Fprintln(w, line)
		fmt.Fprintln(w, wrap(f.Message, 80, "  "))
		if f.Kind == "STREAM" || f.Kind == "TIMEOUTHANDLER" {
			fmt.Fprintln(w, wrap("Evidence: "+f.Evidence+".", 80, "  "))
		}
	}
	if len(rep.Notes) > 0 {
		fmt.Fprintln(w)
		for _, n := range rep.Notes {
			fmt.Fprintln(w, strings.TrimPrefix(wrap("NOTE  "+n, 80, "  "), "  "))
		}
	}
}

// wrap breaks text into lines of at most width characters.
func wrap(s string, width int, indent string) string {
	words := strings.Fields(s)
	var lines []string
	line := indent
	for _, word := range words {
		if len(line) > len(indent) && len(line)+1+len(word) > width {
			lines = append(lines, line)
			line = indent
		}
		if len(line) > len(indent) {
			line += " "
		}
		line += word
	}
	if len(line) > len(indent) {
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func quoteAll(xs []string) string {
	var out []string
	for _, x := range xs {
		out = append(out, fmt.Sprintf("%q", x))
	}
	return strings.Join(out, ", ")
}
