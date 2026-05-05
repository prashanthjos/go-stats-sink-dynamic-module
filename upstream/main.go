// Tiny upstream HTTP service for local testing — sits behind Envoy so that
// proxying traffic through Envoy generates real cluster/upstream counters
// and histograms (envoy.cluster.upstream_*, envoy.cluster.upstream_rq_time,
// etc.) that the stats sink will ship on each flush.
//
// Endpoints:
//   GET /        -> 200 "hello from upstream\n"
//   GET /health  -> 200 "ok"
//   GET /slow    -> sleeps 250ms then 200 "slow\n"   (exercises rq_time histogram)
//   GET /error   -> 500 "boom\n"                     (exercises upstream_rq_5xx)
//   *            -> echoes method + path
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

func main() {
	addr := flag.String("addr", ":18081", "listen address")
	flag.Parse()

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(250 * time.Millisecond)
		_, _ = io.WriteString(w, "slow\n")
	})
	mux.HandleFunc("/error", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("[%s] %s %s", r.RemoteAddr, r.Method, r.URL.Path)
		_, _ = fmt.Fprintf(w, "hello from upstream: %s %s\n", r.Method, r.URL.Path)
	})

	log.Printf("upstream service listening on %s (/, /health, /slow, /error)", *addr)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
