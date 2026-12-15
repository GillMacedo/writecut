package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// listModule is the part of `go list -json` output that describes a module.
type listModule struct {
	Path      string
	Dir       string
	GoMod     string
	GoVersion string
	Main      bool
}

type listError struct {
	Pos string
	Err string
}

// listPkg is the part of `go list -json` output writecut reads.
type listPkg struct {
	ImportPath     string
	Name           string
	Dir            string
	GoFiles        []string
	CgoFiles       []string
	Imports        []string
	ImportMap      map[string]string
	Deps           []string
	Standard       bool
	DepOnly        bool
	Module         *listModule
	Error          *listError
	DepsErrors     []*listError
	DefaultGODEBUG string
}

// Package is one loaded and type-checked package.
type Package struct {
	list  *listPkg
	Path  string
	Files []*ast.File
	Types *types.Package
	Info  *types.Info
	// Main is true for packages of the main module.
	Main bool
	// Full is true for packages of the main module that depend on net/http.
	// Only their function bodies are type-checked and analyzed.
	Full bool
}

// Program is everything loaded from one directory.
type Program struct {
	Fset     *token.FileSet
	Dir      string
	Pkgs     []*Package
	ByPath   map[string]*Package
	Module   *listModule
	Binaries []*Package
	// Untrusted lists the reasons the input can't be trusted. When it is
	// not empty, no result may be printed.
	Untrusted []string

	mainFiles map[string]bool
	src       map[string][]byte
}

// goList runs `go list -e -json -deps ./...` in dir. It never lets the go
// command download modules or toolchains.
func goList(dir string) ([]*listPkg, error) {
	cmd := exec.Command("go", "list", "-e", "-json", "-deps", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("go list failed: %s", firstLines(msg, 6))
	}
	var pkgs []*listPkg
	dec := json.NewDecoder(&stdout)
	for {
		p := new(listPkg)
		if err := dec.Decode(p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("reading go list output: %v", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = append(lines[:n], fmt.Sprintf("(%d more lines)", len(lines)-n))
	}
	return strings.Join(lines, "\n  ")
}

// Load lists, parses and type-checks the packages under dir.
func Load(dir string) (*Program, error) {
	prog := &Program{Fset: token.NewFileSet(), Dir: dir, ByPath: map[string]*Package{}}
	st, err := os.Stat(dir)
	if err != nil {
		prog.Untrusted = append(prog.Untrusted, fmt.Sprintf("%s: no such file or directory", dir))
		return prog, nil
	}
	if !st.IsDir() {
		prog.Untrusted = append(prog.Untrusted, fmt.Sprintf("%s: not a directory or a .go file", dir))
		return prog, nil
	}
	list, err := goList(dir)
	if err != nil {
		prog.Untrusted = append(prog.Untrusted, err.Error())
		return prog, nil
	}

	matched := 0
	for _, lp := range list {
		if !lp.DepOnly {
			matched++
			if lp.Module != nil && lp.Module.Main && prog.Module == nil {
				prog.Module = lp.Module
			}
		}
	}
	if m := prog.Module; m != nil && m.GoMod != "" {
		if reason := checkGoMod(m.GoMod); reason != "" {
			prog.Untrusted = append(prog.Untrusted, relPath(m.GoMod)+": "+reason)
			return prog, nil
		}
	}
	if matched == 0 {
		prog.Untrusted = append(prog.Untrusted, "no Go packages found")
		return prog, nil
	}

	for _, lp := range list {
		main := lp.Module != nil && lp.Module.Main
		full := main && (lp.ImportPath == "net/http" || contains(lp.Deps, "net/http"))
		if lp.Error != nil {
			msg := oneLine(lp.Error.Err)
			if strings.Contains(msg, "GOPROXY=off") || strings.Contains(msg, "missing go.sum entry") {
				msg += " (writecut never downloads; run `go mod download` first)"
			}
			prog.Untrusted = append(prog.Untrusted, fmt.Sprintf("package %s: %s", lp.ImportPath, msg))
		}
		p := &Package{list: lp, Path: lp.ImportPath, Main: main, Full: full}
		prog.Pkgs = append(prog.Pkgs, p)
		prog.ByPath[lp.ImportPath] = p
		if lp.Name == "main" && !lp.DepOnly && main {
			prog.Binaries = append(prog.Binaries, p)
		}
	}
	if len(prog.Untrusted) > 0 {
		return prog, nil
	}
	if prog.ByPath["net/http"] == nil {
		prog.Untrusted = append(prog.Untrusted, "no package here imports net/http, so there is nothing to check")
		return prog, nil
	}

	for _, p := range prog.Pkgs {
		if p.Path == "unsafe" {
			p.Types = types.Unsafe
			continue
		}
		prog.check(p)
	}
	sort.Strings(prog.Untrusted)
	prog.Untrusted = dedupe(prog.Untrusted)
	return prog, nil
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " ..."
	}
	return s
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func dedupe(xs []string) []string {
	var out []string
	for i, x := range xs {
		if i == 0 || x != xs[i-1] {
			out = append(out, x)
		}
	}
	return out
}

type importerFunc func(path string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }

// check parses and type-checks one package. Only packages of the main
// module that reach net/http are checked with function bodies; for the rest
// only their declarations are needed.
func (prog *Program) check(p *Package) {
	lp := p.list
	mode := parser.SkipObjectResolution
	var files []*ast.File
	names := append(append([]string{}, lp.GoFiles...), lp.CgoFiles...)
	for _, name := range names {
		path := filepath.Join(lp.Dir, name)
		src, err := os.ReadFile(path)
		if err != nil {
			if p.Main || !lp.Standard {
				prog.Untrusted = append(prog.Untrusted, fmt.Sprintf("%s: %v", prog.rel(path), err))
			}
			continue
		}
		f, err := parser.ParseFile(prog.Fset, path, src, mode)
		if err != nil {
			if p.Main || !lp.Standard {
				prog.Untrusted = append(prog.Untrusted, fmt.Sprintf("%s: doesn't parse as Go: %s", prog.rel(path), oneLine(prog.relErr(err.Error()))))
			}
			if f == nil {
				continue
			}
		}
		if p.Full {
			if prog.src == nil {
				prog.src = map[string][]byte{}
			}
			prog.src[path] = src
		}
		if p.Main && len(src) > 0 && src[len(src)-1] != '\n' {
			prog.Untrusted = append(prog.Untrusted, fmt.Sprintf("%s: doesn't end with a newline, so it may have been cut off (gofmt always writes one)", prog.rel(path)))
		}
		files = append(files, f)
	}
	p.Files = files
	var typeErrs []string
	conf := types.Config{
		Importer: importerFunc(func(path string) (*types.Package, error) {
			if path == "unsafe" {
				return types.Unsafe, nil
			}
			if m, ok := lp.ImportMap[path]; ok {
				path = m
			}
			dep := prog.ByPath[path]
			if dep == nil || dep.Types == nil {
				return nil, fmt.Errorf("package %s was not loaded", path)
			}
			return dep.Types, nil
		}),
		FakeImportC:      len(lp.CgoFiles) > 0,
		IgnoreFuncBodies: !p.Full,
		Error: func(err error) {
			if len(typeErrs) < 5 {
				typeErrs = append(typeErrs, prog.relErr(err.Error()))
			}
		},
	}
	if p.Full {
		p.Info = &types.Info{
			Types:      map[ast.Expr]types.TypeAndValue{},
			Defs:       map[*ast.Ident]types.Object{},
			Uses:       map[*ast.Ident]types.Object{},
			Selections: map[*ast.SelectorExpr]*types.Selection{},
			Instances:  map[*ast.Ident]types.Instance{},
		}
	}
	pkg, _ := conf.Check(lp.ImportPath, prog.Fset, files, p.Info)
	p.Types = pkg
	if len(typeErrs) > 0 && (p.Main || !lp.Standard) {
		prog.Untrusted = append(prog.Untrusted, fmt.Sprintf("package %s doesn't type-check: %s", lp.ImportPath, typeErrs[0]))
	}
}

// isMainPos reports whether pos is in a file of the main module.
func (prog *Program) isMainPos(pos token.Pos) bool {
	if prog.mainFiles == nil {
		prog.mainFiles = map[string]bool{}
		for _, p := range prog.Pkgs {
			if p.Main {
				for _, f := range p.Files {
					prog.mainFiles[prog.Fset.Position(f.Pos()).Filename] = true
				}
			}
		}
	}
	return prog.mainFiles[prog.Fset.Position(pos).Filename]
}

// rel returns path relative to the working directory when that is shorter.
func (prog *Program) rel(path string) string {
	return relPath(path)
}

func relPath(path string) string {
	for _, env := range []string{"GOROOT", "GOMODCACHE"} {
		if dir := goEnv(env); dir != "" && strings.HasPrefix(path, dir+string(filepath.Separator)) {
			return "$" + env + path[len(dir):]
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		return path
	}
	if r, err := filepath.Rel(wd, path); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return path
}

// relErr shortens absolute file names inside an error message.
func (prog *Program) relErr(msg string) string {
	wd, err := os.Getwd()
	if err != nil {
		return msg
	}
	return strings.ReplaceAll(msg, wd+string(filepath.Separator), "")
}

var goEnvCache = map[string]string{}

// goEnv returns `go env NAME`, cached.
func goEnv(name string) string {
	if v, ok := goEnvCache[name]; ok {
		return v
	}
	out, err := exec.Command("go", "env", name).Output()
	v := ""
	if err == nil {
		v = strings.TrimSpace(string(out))
	}
	goEnvCache[name] = v
	return v
}

// checkGoMod refuses a go.mod that looks cut off. Without a go line the go
// command assumes go 1.16, so a cut go.mod would change how the module
// builds instead of failing.
func checkGoMod(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return "doesn't end with a newline, so it may have been cut off"
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "go" {
			return ""
		}
	}
	return "has no go line (go mod tidy always writes one), so it may have been cut off; Go would treat it as go 1.16"
}
