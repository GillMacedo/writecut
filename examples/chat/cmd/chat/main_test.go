package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests run the real servers with net/http. The public server's
// WriteTimeout is shortened from 15s to 300ms, and the streams write every
// 50ms, so a full stream (30 writes) takes 1.5s.

func serve(t *testing.T, srv *http.Server) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return "http://" + l.Addr().String()
}

// lines reads the response and returns its non-empty lines, the status
// and the read error.
func lines(t *testing.T, url string) ([]string, int, error) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	var out []string
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if sc.Text() != "" {
			out = append(out, sc.Text())
		}
	}
	return out, resp.StatusCode, sc.Err()
}

func setup(t *testing.T) (pub, adm string) {
	tick = 50 * time.Millisecond
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 30; i++ {
			fmt.Fprintf(w, "data: token %d\n\n", i)
			w.(http.Flusher).Flush()
			time.Sleep(tick)
		}
	}))
	t.Cleanup(upstream.Close)
	p, a := newServers("", "", upstream.URL)
	if p.WriteTimeout != 15*time.Second {
		t.Fatalf("public WriteTimeout = %v, want 15s", p.WriteTimeout)
	}
	p.WriteTimeout = 300 * time.Millisecond
	p.ErrorLog = nil
	return serve(t, p), serve(t, a)
}

func TestServers(t *testing.T) {
	pub, adm := setup(t)
	cases := []struct {
		url      string
		complete bool
		status   int
	}{
		{pub + "/events", false, 200},
		{pub + "/export", false, 200},
		{pub + "/llm/chat", false, 200},
		{pub + "/watch", true, 200},
		{adm + "/tail", true, 200},
		{adm + "/progress", false, 500},
	}
	var wg sync.WaitGroup
	for _, c := range cases {
		c := c
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, status, err := lines(t, c.url)
			t.Logf("%s: status %d, %d lines, read error %v", c.url, status, len(got), err)
			if status != c.status {
				t.Errorf("%s: status %d, want %d", c.url, status, c.status)
			}
			if c.complete && (len(got) != 30 || err != nil) {
				t.Errorf("%s: got %d lines and error %v, want all 30 and no error", c.url, len(got), err)
			}
			if !c.complete && c.status == 200 {
				if len(got) >= 30 {
					t.Errorf("%s: got all %d lines, want the stream cut short", c.url, len(got))
				}
				if err != io.ErrUnexpectedEOF {
					t.Errorf("%s: read error %v, want unexpected EOF", c.url, err)
				}
			}
			if c.status == 500 && !strings.Contains(strings.Join(got, " "), "streaming unsupported") {
				t.Errorf("%s: body %q, want streaming unsupported", c.url, got)
			}
		}()
	}
	wg.Wait()
}

func TestHealth(t *testing.T) {
	pub, _ := setup(t)
	got, status, err := lines(t, pub+"/health")
	if status != 200 || err != nil || len(got) != 1 || got[0] != "ok" {
		t.Fatalf("health: %d %q %v", status, got, err)
	}
}
