// A read-only upstream for a public installation. There is no control listener.
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	g "github.com/abhinav28birajdar/nexusflow/internal/gateway"
)

func sample(id string) http.Handler {
	var requests atomic.Uint64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch {
		case r.Method != http.MethodGet || r.ContentLength != 0 || r.URL.RawQuery != "":
			w.WriteHeader(http.StatusBadRequest)
		case r.URL.Path == "/health":
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/demo" || r.URL.Path == "/hello":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(struct {
				ID      string `json:"id"`
				Counter uint64 `json:"counter"`
			}{id, requests.Add(1)})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func main() {
	id := os.Getenv("ID")
	if id != "demo1" && id != "demo2" {
		log.Fatal("unknown sample instance")
	}
	stop := g.Tracing(context.Background(), id)
	defer stop()
	s := http.Server{Addr: ":9000", Handler: g.TraceHTTP(id, sample(id)),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
		MaxHeaderBytes: 8192}
	log.Fatal(s.ListenAndServe())
}
