package main

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// call runs build_report against the real server with the given
// WriteTimeout, the tool taking 600ms.
func call(t *testing.T, writeTimeout time.Duration, lift bool) (string, error) {
	t.Helper()
	work = 600 * time.Millisecond
	srv := newServer("")
	if srv.WriteTimeout != 10*time.Second {
		t.Fatalf("WriteTimeout = %v, want 10s", srv.WriteTimeout)
	}
	srv.WriteTimeout = writeTimeout
	if lift {
		// The fix writecut suggests: lift the write deadline in a wrapper.
		next := srv.Handler
		srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NewResponseController(w).SetWriteDeadline(time.Time{})
			next.ServeHTTP(w, r)
		})
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(l)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + l.Addr().String() + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "build_report", Arguments: map[string]any{"days": 7}})
	if err != nil {
		return "", err
	}
	return res.Content[0].(*mcp.TextContent).Text, nil
}

func TestSlowToolFailsUnderWriteTimeout(t *testing.T) {
	_, err := call(t, 300*time.Millisecond, false)
	if err == nil || !strings.Contains(err.Error(), "EOF") {
		t.Fatalf("got error %v, want the call to fail with EOF", err)
	}
	t.Logf("with a 300ms WriteTimeout: %v", err)
}

func TestSlowToolWorksWithoutWriteTimeout(t *testing.T) {
	got, err := call(t, 0, false)
	if err != nil || got != "report ready" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestSlowToolWorksWithLiftedDeadline(t *testing.T) {
	got, err := call(t, 300*time.Millisecond, true)
	if err != nil || got != "report ready" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// TestSSESessionEndsAtWriteTimeout opens a session on the SSE transport,
// waits longer than the WriteTimeout, then makes a quick call.
func TestSSESessionEndsAtWriteTimeout(t *testing.T) {
	for _, wt := range []time.Duration{0, 300 * time.Millisecond} {
		work = 0
		srv := newServer("")
		srv.WriteTimeout = wt
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go srv.Serve(l)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
		cs, err := c.Connect(ctx, &mcp.SSEClientTransport{Endpoint: "http://" + l.Addr().String() + "/sse"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(600 * time.Millisecond)
		_, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "build_report", Arguments: map[string]any{"days": 1}})
		if wt == 0 && err != nil {
			t.Errorf("without WriteTimeout: %v", err)
		}
		if wt > 0 && (err == nil || !strings.Contains(err.Error(), "EOF")) {
			t.Errorf("with WriteTimeout %v: error %v, want EOF", wt, err)
		}
		if wt > 0 {
			t.Logf("with a %v WriteTimeout: %v", wt, err)
		}
		cs.Close()
		cancel()
		srv.Close()
	}
}
