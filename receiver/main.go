// Tiny HTTP receiver for local testing of the http_json stats sink.
// POST /post  -> pretty-prints the JSON payload to stdout and responds 200.
// GET  /health -> 200 "ok".
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net/http"
	"time"
)

func main() {
	addr := flag.String("addr", ":18080", "listen address")
	flag.Parse()

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("/post", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, body, "", "  "); err != nil {
			log.Printf("[%s] %d bytes (non-JSON): %s", time.Now().Format(time.RFC3339), len(body), string(body))
		} else {
			log.Printf("[%s] %d bytes:\n%s", time.Now().Format(time.RFC3339), len(body), pretty.String())
		}
		w.WriteHeader(http.StatusOK)
	})

	log.Printf("stats receiver listening on %s (POST /post, GET /health)", *addr)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
