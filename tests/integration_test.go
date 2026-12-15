// Package tests runs writecut as a built binary on the examples, runs the
// examples' own tests that show each finding with net/http, and feeds it
// broken copies of the examples.
package tests

import (
	"bytes"
	"encoding/json"
	"go/version"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "writecut-test")
	if err != nil {
		panic(err)
	}
	bin = filepath.Join(dir, "writecut")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, "./plugin/scripts")
	cmd.Dir = ".."
	if out, err := cmd.CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type finding struct {
	Kind    string
	File    string
	Handler string
	Route   string
}

type report struct {
	Findings  []finding
	Untrusted []string
}

func writecut(t *testing.T, args ...string) (report, int, string) {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"-json"}, args...)...)
	cmd.Dir = ".."
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	var rep report
	if e := json.Unmarshal(out.Bytes(), &rep); e != nil {
		t.Fatalf("not JSON: %v\n%s", e, out.String())
	}
	return rep, code, out.String()
}

func summary(rep report) []string {
	var out []string
	for _, f := range rep.Findings {
		out = append(out, f.Kind+" "+f.Handler+" "+f.Route)
	}
	sort.Strings(out)
	return out
}

// goAtLeast reports whether the Go running the tests is at least v.
func goAtLeast(v string) bool {
	return version.Compare(runtime.Version(), "go"+v) >= 0
}

func TestChat(t *testing.T) {
	rep, code, out := writecut(t, "-fail", "examples/chat")
	want := []string{
		"PROXY httputil.NewSingleHostReverseProxy /llm/",
		"STREAM handleEvents GET /events",
		"STREAM handleExport GET /export",
		"TIMEOUTHANDLER handleProgress ",
	}
	if got := summary(rep); strings.Join(got, "|") != strings.Join(want, "|") || code != 1 {
		t.Fatalf("exit %d, got %q, want %q\n%s", code, got, want, out)
	}
	if _, code, _ := writecut(t, "examples/chat"); code != 0 {
		t.Fatalf("exit %d without -fail, want 0", code)
	}
}

func TestHealthy(t *testing.T) {
	rep, code, out := writecut(t, "-fail", "examples/healthy")
	if code != 0 || len(rep.Findings) != 0 {
		t.Fatalf("exit %d, findings %q\n%s", code, summary(rep), out)
	}
}

func TestMCP(t *testing.T) {
	if !goAtLeast("1.25") {
		t.Skip("examples/mcp needs Go 1.25, like the MCP go-sdk")
	}
	rep, code, out := writecut(t, "-fail", "examples/mcp")
	want := []string{"MCP mcp.NewSSEHandler /sse", "MCP mcp.NewStreamableHTTPHandler /mcp"}
	if got := summary(rep); strings.Join(got, "|") != strings.Join(want, "|") || code != 1 {
		t.Fatalf("exit %d, got %q, want %q\n%s", code, got, want, out)
	}
}

func TestCutFile(t *testing.T) {
	for _, args := range [][]string{{"examples/testdata/cut"}, {"-fail", "examples/testdata/cut"}} {
		rep, code, out := writecut(t, args...)
		if code != 3 || len(rep.Untrusted) == 0 || len(rep.Findings) != 0 {
			t.Fatalf("%v: exit %d\n%s", args, code, out)
		}
	}
}

// TestExamplesOwnTests runs the tests in each example module. They start
// the real servers and show each finding (or its absence) with net/http.
func TestExamplesOwnTests(t *testing.T) {
	dirs := []string{"chat", "healthy"}
	if goAtLeast("1.25") {
		dirs = append(dirs, "mcp")
	}
	for _, d := range dirs {
		t.Run(d, func(t *testing.T) {
			cmd := exec.Command("go", "test", "-count=1", "./...")
			cmd.Dir = filepath.Join("..", "examples", d)
			cmd.Env = append(os.Environ(), "GOFLAGS=", "GOPROXY=off")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("go test in examples/%s: %v\n%s", d, err, out)
			}
		})
	}
}

func TestChatBinaryStarts(t *testing.T) {
	cmd := exec.Command("go", "run", "./cmd/chat", "-check")
	cmd.Dir = filepath.Join("..", "examples", "chat")
	cmd.Env = append(os.Environ(), "GOFLAGS=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// copyDir copies an example to a temporary directory.
func copyDir(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

const buildLog = `# example.com/chat/cmd/chat
cmd/chat/main.go:75:2: undefined: stream
FAIL	example.com/chat/cmd/chat [build failed]
`

// TestBrokenInputs replaces every Go file and go.mod of the stdlib
// examples, one at a time with the others real, by an empty file, garbage,
// its first half and a build log. Each must exit 3 with no findings, with
// and without -fail.
func TestBrokenInputs(t *testing.T) {
	garbage := []byte("\x00\xff\xfe\x01 not go \x89PNG\r\n\x1a\n")
	for _, ex := range []string{"chat", "healthy"} {
		src := filepath.Join("..", "examples", ex)
		var files []string
		filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && !strings.HasSuffix(path, "_test.go") && (strings.HasSuffix(path, ".go") || d.Name() == "go.mod") {
				rel, _ := filepath.Rel(src, path)
				files = append(files, rel)
			}
			return nil
		})
		if len(files) < 2 {
			t.Fatalf("examples/%s: found %d files", ex, len(files))
		}
		for _, rel := range files {
			orig, err := os.ReadFile(filepath.Join(src, rel))
			if err != nil {
				t.Fatal(err)
			}
			variants := map[string][]byte{
				"empty":     {},
				"garbage":   garbage,
				"half":      orig[:len(orig)/2],
				"build log": []byte(buildLog),
			}
			for name, content := range variants {
				t.Run(ex+"/"+rel+"/"+name, func(t *testing.T) {
					dir := copyDir(t, src)
					if err := os.WriteFile(filepath.Join(dir, rel), content, 0o644); err != nil {
						t.Fatal(err)
					}
					for _, args := range [][]string{{dir}, {"-fail", dir}} {
						rep, code, out := writecut(t, args...)
						if code != 3 || len(rep.Untrusted) == 0 || len(rep.Findings) != 0 {
							t.Fatalf("exit %d, findings %q, want exit 3 and no result\n%s", code, summary(rep), out)
						}
					}
				})
			}
		}
	}
}

// TestBadArguments covers arguments that aren't a module.
func TestBadArguments(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "build.log")
	os.WriteFile(logFile, []byte(buildLog), 0o644)
	for name, arg := range map[string]string{
		"build log":       logFile,
		"missing path":    filepath.Join(t.TempDir(), "missing"),
		"empty directory": t.TempDir(),
	} {
		for _, args := range [][]string{{arg}, {"-fail", arg}} {
			rep, code, out := writecut(t, args...)
			if code != 3 || len(rep.Untrusted) == 0 {
				t.Fatalf("%s %v: exit %d\n%s", name, args, code, out)
			}
		}
	}
}
