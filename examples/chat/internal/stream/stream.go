// Package stream writes server-sent events and newline-delimited JSON.
package stream

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// Events sends one event per tick until the client goes away or count
// events were sent.
func Events(w http.ResponseWriter, r *http.Request, tick time.Duration, count int) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for i := 0; i < count; i++ {
		fmt.Fprintf(w, "data: %d\n\n", i)
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(tick):
		}
	}
}

// Row writes one JSON line and flushes it.
func Row(w http.ResponseWriter, v any) error {
	if err := json.NewEncoder(w).Encode(v); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}
