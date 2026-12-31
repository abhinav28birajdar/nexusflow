package main

import (
	"context"
	"encoding/json"
	"fmt"
	g "github.com/abhinav28birajdar/nexusflow/internal/gateway"

	"io"
	"log"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

func main() {
	stop := g.Tracing(context.Background(), os.Getenv("ID"))
	defer stop()
	var requests, writes atomic.Int64
	var failed atomic.Bool
	var delay atomic.Int64
	control := http.NewServeMux()
	control.HandleFunc("POST /mode", func(w http.ResponseWriter, r *http.Request) {
		failed.Store(r.FormValue("fail") == "1")
		var n int64
		fmt.Sscan(r.FormValue("delay"), &n)
		delay.Store(min(30000, max(0, n)))
	})
	go http.ListenAndServe(os.Getenv("CONTROL"), control)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failed.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/health" {
			w.WriteHeader(204)
			return
		}
		n := requests.Add(1)
		if r.Method == "POST" {
			writes.Add(1)
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(time.Duration(delay.Load()) * time.Millisecond):
		}
		if r.URL.Path == "/stream" {
			for i := range 3 {
				fmt.Fprintln(w, i)
				w.(http.Flusher).Flush()
				time.Sleep(100 * time.Millisecond)
			}
			return
		}
		b, _ := io.ReadAll(io.LimitReader(r.Body, 65536))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=30")
		w.Header().Set("Vary", "Accept-Language")
		w.Header().Add("X-Multi", "one")
		w.Header().Add("X-Multi", "two")
		json.NewEncoder(w).Encode(map[string]any{"id": os.Getenv("ID"), "counter": n, "writes": writes.Load(), "path": r.URL.EscapedPath(), "query": r.URL.RawQuery, "body": string(b), "test": r.Header.Get("X-Test"), "credential": r.Header.Get("X-Api-Key") != "" || r.Header.Get("Authorization") != ""})
	})
	log.Fatal(http.ListenAndServe(os.Getenv("ADDR"), g.TraceHTTP("demo", h)))
}
