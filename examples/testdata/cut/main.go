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

	smux