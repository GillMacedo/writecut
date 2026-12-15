package main

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// The public server's WriteTimeout is shortened from 15s to 300ms and the
// streams write every 50ms. Every stream must arrive whole.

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

func lines(url string) ([]string, int, error) {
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

func TestEveryStreamArrivesWhole(t *testing.T) {
	tick = 50 * time.Millisecond
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 30; i++ {
			fmt.Fprintf(w, "data: token %d\n\n", i)
			w.(http.Flusher).Flush()
			time.Sleep(tick)
		}
	}))
	defer upstream.Close()
	p, s := newServers("", "", upstream.URL)
	if p.WriteTimeout != 15*time.Second {
		t.Fatalf("WriteTimeout = %v, want 15s", p.WriteTimeout)
	}
	p.WriteTimeout = 300 * time.Millisecond
	pub, str := serve(t, p), serve(t, s)
	cases := []struct {
		url   string
		lines int
	}{
		{pub + "/events", 30},
		{pub + "/export", 30},
		{pub + "/ws", 30},
		{pub + "/llm/chat", 30},
		{pub + "/poll", 1},
		{pub + "/report", 1},
		{str + "/tail", 30},
	}
	var wg sync.WaitGroup
	for _, c := range cases {
		c := c
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, status, err := lines(c.url)
			if status != 200 || err != nil || len(got) != c.lines {
				t.Errorf("%s: status %d, %d lines, error %v; want 200, %d lines, no error", c.url, status, len(got), err, c.lines)
			}
		}()
	}
	wg.Wait()
}
