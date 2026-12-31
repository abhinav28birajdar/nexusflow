// The preview has no database credentials and can make only one fixed request.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

//go:embed index.html app.js style.css
var files embed.FS

type sample struct {
	ID      string `json:"id"`
	Counter int64  `json:"counter"`
}

func preview(client *http.Client) http.Handler {
	slots := make(chan struct{}, 16)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Method != "GET" || r.URL.RawQuery != "" || r.ContentLength != 0 || r.URL.IsAbs() {
			http.Error(w, "Invalid request", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/", "/style.css", "/app.js":
			path := r.URL.Path[1:]
			if path == "" {
				path = "index.html"
			}
			b, e := files.ReadFile(path)
			if e != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", map[string]string{"index.html": "text/html; charset=utf-8", "app.js": "text/javascript; charset=utf-8", "style.css": "text/css; charset=utf-8"}[path])
			w.Write(b)
		case "/demo":
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				http.Error(w, "Busy", http.StatusServiceUnavailable)
				return
			}
			req, _ := http.NewRequestWithContext(r.Context(), "GET", "http://127.0.0.1:18080/preview", nil)
			res, e := client.Do(req)
			if e != nil {
				http.Error(w, "Gateway unavailable", http.StatusServiceUnavailable)
				return
			}
			defer res.Body.Close()
			w.Header().Set("Content-Type", "application/json")
			if res.StatusCode == 429 {
				seconds, _ := strconv.Atoi(res.Header.Get("Retry-After"))
				w.Header().Set("Retry-After", fmt.Sprint(max(1, seconds)))
				w.WriteHeader(429)
				io.WriteString(w, `{"error":"Shared quota reached"}`)
				return
			}
			var v sample
			if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&v) != nil || (v.ID != "demo1" && v.ID != "demo2") || v.Counter < 1 {
				w.WriteHeader(503)
				io.WriteString(w, `{"error":"Sample unavailable"}`)
				return
			}
			json.NewEncoder(w).Encode(v)
		default:
			http.NotFound(w, r)
		}
	})
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	c := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 16, MaxResponseHeaderBytes: 8192, IdleConnTimeout: 15 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	s := http.Server{Addr: "127.0.0.1:18085", Handler: preview(c), ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 8 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 8192}
	go func() { <-ctx.Done(); s.Close() }()
	if e := s.ListenAndServe(); e != http.ErrServerClosed {
		log.Fatal(e)
	}
}
