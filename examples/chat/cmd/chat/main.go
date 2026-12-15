// Command chat is a made-up chat service. Its public server has a
// WriteTimeout, as security checklists ask for, and its admin server has
// none.
package main

import (
	"flag"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"example.com/chat/internal/stream"
)

// tick is how often the streams write. Tests make it shorter.
var tick = 2 * time.Second

func main() {
	addr := flag.String("addr", "localhost:8080", "public address")
	admin := flag.String("admin", "localhost:8081", "admin address")
	upstream := flag.String("upstream", "http://localhost:9000", "model server to proxy to")
	check := flag.Bool("check", false, "build the servers and exit")
	flag.Parse()

	pub, adm := newServers(*addr, *admin, *upstream)
	if *check {
		return
	}
	go func() { log.Fatal(adm.ListenAndServe()) }()
	log.Fatal(pub.ListenAndServe())
}

func newServers(addr, adminAddr, upstream string) (*http.Server, *http.Server) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /events", handleEvents)
	mux.HandleFunc("GET /export", handleExport)
	mux.HandleFunc("GET /watch", handleWatch)
	mux.HandleFunc("GET /health", handleHealth)
	u, err := url.Parse(upstream)
	if err != nil {
		log.Fatal(err)
	}
	mux.Handle("/llm/", httputil.NewSingleHostReverseProxy(u))

	pub := &http.Server{
		Addr:              addr,
		Handler:           logged(mux),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}

	amux := http.NewServeMux()
	amux.HandleFunc("GET /tail", handleTail)
	amux.Handle("GET /progress", http.TimeoutHandler(http.HandlerFunc(handleProgress), time.Minute, "too slow"))
	adm := &http.Server{
		Addr:              adminAddr,
		Handler:           logged(amux),
		ReadHeaderTimeout: 5 * time.Second,
	}
	return pub, adm
}

func logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start))
	})
}

// handleEvents streams events for a minute. The WriteTimeout ends it early.
func handleEvents(w http.ResponseWriter, r *http.Request) {
	stream.Events(w, r, tick, 30)
}

// handleExport writes one JSON line per message as it reads them.
func handleExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	for i := 0; i < 30; i++ {
		if err := stream.Row(w, map[string]int{"message": i}); err != nil {
			return
		}
		time.Sleep(tick)
	}
}

// handleWatch streams like handleEvents, but lifts the write deadline first,
// so the WriteTimeout doesn't cut it.
func handleWatch(w http.ResponseWriter, r *http.Request) {
	if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	stream.Events(w, r, tick, 30)
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte("ok\n"))
}

// handleTail streams on the admin server, which has no WriteTimeout.
func handleTail(w http.ResponseWriter, r *http.Request) {
	stream.Events(w, r, tick, 30)
}

// handleProgress streams under http.TimeoutHandler, which can't flush.
func handleProgress(w http.ResponseWriter, r *http.Request) {
	stream.Events(w, r, tick, 30)
}
