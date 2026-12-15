// Command healthy serves the same kinds of streams as examples/chat, written
// so that no WriteTimeout or TimeoutHandler cuts them. writecut must stay
// quiet here.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

var tick = 2 * time.Second

func main() {
	addr := flag.String("addr", "localhost:8080", "public address")
	streams := flag.String("streams", "localhost:8082", "address for long streams")
	upstream := flag.String("upstream", "http://localhost:9000", "model server to proxy to")
	check := flag.Bool("check", false, "build the servers and exit")
	flag.Parse()
	pub, str := newServers(*addr, *streams, *upstream)
	if *check {
		return
	}
	go func() { log.Fatal(str.ListenAndServe()) }()
	log.Fatal(pub.ListenAndServe())
}

func newServers(addr, streamsAddr, upstream string) (*http.Server, *http.Server) {
	u, err := url.Parse(upstream)
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /events", handleEvents)
	mux.HandleFunc("GET /export", handleExport)
	mux.HandleFunc("GET /ws", handleSocket)
	mux.HandleFunc("GET /poll", handlePoll)
	mux.Handle("GET /report", http.TimeoutHandler(http.HandlerFunc(handleReport), time.Second, "too slow"))
	mux.Handle("/llm/", streaming(httputil.NewSingleHostReverseProxy(u)))
	pub := &http.Server{
		Addr:              addr,
		Handler:           logged(mux),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      15 * time.Second,
	}

	smux := http.NewServeMux()
	smux.HandleFunc("GET /tail", handleTail)
	str := &http.Server{
		Addr:              streamsAddr,
		Handler:           logged(smux),
		ReadHeaderTimeout: 5 * time.Second,
	}
	return pub, str
}

func logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start))
	})
}

// streaming lifts the write deadline for everything it wraps.
func streaming(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := noDeadline(w); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func noDeadline(w http.ResponseWriter) error {
	return http.NewResponseController(w).SetWriteDeadline(time.Time{})
}

func events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	for i := 0; i < 30; i++ {
		fmt.Fprintf(w, "data: %d\n\n", i)
		if err := rc.Flush(); err != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(tick):
		}
	}
}

// handleEvents lifts the deadline through a helper, then streams.
func handleEvents(w http.ResponseWriter, r *http.Request) {
	if err := noDeadline(w); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	events(w, r)
}

// handleExport moves the deadline forward before each line.
func handleExport(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	for i := 0; i < 30; i++ {
		if err := rc.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}
		if err := enc.Encode(map[string]int{"message": i}); err != nil {
			return
		}
		if err := rc.Flush(); err != nil {
			return
		}
		time.Sleep(tick)
	}
}

// handleSocket takes over the connection, as websocket libraries do.
// net/http clears the deadlines of a hijacked connection.
func handleSocket(w http.ResponseWriter, r *http.Request) {
	conn, bw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	bw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nConnection: close\r\n\r\n")
	bw.Flush()
	for i := 0; i < 30; i++ {
		if _, err := fmt.Fprintf(conn, "frame %d\n", i); err != nil {
			return
		}
		time.Sleep(tick)
	}
}

// handlePoll sends headers at once and answers within a tick: one flush,
// not a stream.
func handlePoll(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	http.NewResponseController(w).Flush()
	time.Sleep(tick)
	w.Write([]byte("nothing new\n"))
}

// handleReport is quick and doesn't flush, so TimeoutHandler suits it.
func handleReport(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte("report\n"))
}

// handleTail streams on the server that has no WriteTimeout.
func handleTail(w http.ResponseWriter, r *http.Request) {
	events(w, r)
}
