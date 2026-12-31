package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/felixge/httpsnoop"
	"go.opentelemetry.io/otel/trace"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

func ip(r *http.Request) string { h, _, _ := net.SplitHostPort(r.RemoteAddr); return h }
func internalHeader(k string) bool {
	k = strings.ToLower(k)
	return k == "x-api-key" || k == "authorization" || k == "proxy-authorization" || k == "forwarded" || k == "x-real-ip" || k == "x-request-id" || k == "x-original-url" || k == "x-rewrite-url" || strings.HasPrefix(k, "x-forwarded") || strings.HasPrefix(k, "x-user") || strings.HasPrefix(k, "x-auth") || strings.HasPrefix(k, "x-internal") || strings.HasPrefix(k, "x-nexusflow") || strings.HasPrefix(k, "x-remote-") || strings.HasPrefix(k, "x-identity")
}
func safeURL(r *http.Request) bool {
	if r.URL.IsAbs() || r.URL.Host != "" || strings.Contains(r.URL.Path, "//") || strings.ContainsAny(r.URL.Path, "\\\x00%\r\n") || strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") {
		return false
	}
	for _, s := range strings.Split(r.URL.Path, "/") {
		if s == "." || s == ".." {
			return false
		}
	}
	_, e := url.ParseQuery(r.URL.RawQuery)
	return e == nil
}
func transform(r *http.Request, a *Route) error {
	if a.Rewrite != "" {
		suffix := strings.TrimPrefix(r.URL.Path, a.Path)
		r.URL.Path = a.Rewrite
		if suffix != "" {
			r.URL.Path = strings.TrimSuffix(a.Rewrite, "/") + "/" + strings.TrimPrefix(suffix, "/")
		}
		r.URL.RawPath = ""
	}
	if len(a.Query) > 0 {
		v := r.URL.Query()
		for k, x := range a.Query {
			v.Set(k, x)
		}
		r.URL.RawQuery = v.Encode()
	}
	if len(a.Fields) == 0 {
		return nil
	}
	t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if t != "application/json" || r.Header.Get("Content-Encoding") != "" {
		return bad("JSON object required")
	}
	b, e := io.ReadAll(io.LimitReader(r.Body, 65537))
	r.Body.Close()
	if e != nil || len(b) > 65536 {
		return statusError{413, "JSON exceeds limit"}
	}
	var v map[string]json.RawMessage
	if json.Unmarshal(b, &v) != nil || v == nil {
		return bad("JSON object required")
	}
	for k, x := range a.Fields {
		v[k], _ = json.Marshal(x)
	}
	b, _ = json.Marshal(v)
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	r.TransferEncoding = nil
	for _, k := range []string{"Content-Length", "Content-Md5", "Digest", "Content-Digest", "ETag"} {
		r.Header.Del(k)
	}
	return nil
}
func (g *Gateway) data(w http.ResponseWriter, r *http.Request) {
	rec := &record{Request: w.Header().Get("X-Request-Id"), Trace: trace.SpanContextFromContext(r.Context()).TraceID().String(), Cache: "bypass"}
	start := time.Now()
	inflight.Inc()
	defer inflight.Dec()
	defer func() {
		rec.Latency = float64(time.Since(start).Microseconds()) / 1000
		if rec.Status == 0 {
			rec.Status = 502
		}
		g.record(rec)
	}()
	m := httpsnoop.CaptureMetricsFn(w, func(w http.ResponseWriter) {
		if e := g.proxy(w, r, rec); e != nil {
			fail(w, e)
		}
	})
	rec.Status = m.Code
}
func (g *Gateway) proxy(w http.ResponseWriter, r *http.Request, rec *record) error {
	if r.Header.Get("X-Api-Key") != "" && r.Header.Get("Authorization") != "" {
		return unauthorized
	}
	if !safeURL(r) || r.Header.Get("Upgrade") != "" {
		return statusError{400, "unsupported target"}
	}
	s := g.current.Load()
	if s == nil || time.Now().Unix()-g.checked.Load() > 15 {
		return unavailable
	}
	a, allow := s.match(r)
	if a == nil {
		if allow != "" {
			w.Header().Set("Allow", allow)
			return statusError{405, "method not allowed"}
		}
		return missing
	}
	rec.Route = a.ID
	ms := a.Timeout
	if ms == 0 {
		ms = 15000
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(ms)*time.Millisecond)
	defer cancel()
	r = r.WithContext(ctx)
	if r.ContentLength > 8<<20 {
		return statusError{413, "body too large"}
	}
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	}
	key, user, e := g.authorize(r, a)
	if e != nil {
		if !g.attempt(ip(r)) {
			return statusError{429, "try again later"}
		}
		return e
	}
	if e = g.limit(w, r, s, a, key, user); e != nil {
		return e
	}
	if e = transform(r, a); e != nil {
		return e
	}
	hit, k := g.lookup(w, r, s, a, rec)
	if hit {
		return nil
	}
	write := r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"
	related := false
	if write {
		for _, route := range s.Routes {
			if route.Service == a.Service && s.cache[route.ID].ID != "" {
				related = true
				break
			}
		}
	}
	if related && g.invalidate(ctx, a.Service) != nil {
		return unavailable
	}
	p := httputil.ReverseProxy{
		ErrorLog:  log.New(io.Discard, "", 0),
		Transport: attempts{s.pools[a.Service], a, rec},
		Rewrite: func(pr *httputil.ProxyRequest) {
			q := pr.Out
			cookies := q.Cookies()
			q.Header.Del("Cookie")
			for _, c := range cookies {
				if !strings.HasPrefix(c.Name, "nf_") {
					q.AddCookie(c)
				}
			}
			q.Header.Del("X-Trace-Id")
			q.Header.Del("Tracestate")
			q.Header.Del("Traceparent")
			q.Header.Del("Baggage")
			for h := range q.Header {
				if internalHeader(h) {
					q.Header.Del(h)
				}
			}
			for _, h := range a.Remove {
				q.Header.Del(h)
			}
			for h, v := range a.Set {
				q.Header.Set(h, v)
			}
			q.Header.Del("Idempotency-Key")
			q.Header.Del("X-Idempotency-Key")
			q.Header.Set("X-Request-Id", rec.Request)
			pr.SetXForwarded()
		},
		ModifyResponse: func(res *http.Response) error {
			for _, c := range res.Cookies() {
				if strings.HasPrefix(c.Name, "nf_") {
					res.Header.Del("Set-Cookie")
					break
				}
			}
			for h := range res.Header {
				if strings.EqualFold(h, "X-Trace-Id") || internalHeader(h) || strings.HasPrefix(strings.ToLower(h), "access-control-") {
					res.Header.Del(h)
				}
			}
			if related {
				if g.invalidate(ctx, a.Service) != nil {
					depErrors.WithLabelValues("invalidation").Inc()
				}
			}
			if k != "" {
				return g.fill(ctx, k, res, s.cache[a.ID])
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, e error) {
			var ne net.Error
			var large *http.MaxBytesError
			switch {
			case errors.Is(e, unavailable):
				fail(w, unavailable)
			case errors.Is(e, context.DeadlineExceeded) || errors.As(e, &ne) && ne.Timeout():
				fail(w, statusError{504, "upstream timeout"})
			case errors.As(e, &large):
				fail(w, statusError{413, "body too large"})
			default:
				fail(w, statusError{502, "upstream failure"})
			}
		},
	}
	p.ServeHTTP(w, r)
	return nil
}
func (g *Gateway) guard(h http.Handler, data bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if x := recover(); x != nil {
				if x == http.ErrAbortHandler {
					panic(x)
				}
				fail(w, statusError{500, "internal error"})
			}
		}()
		w.Header().Set("X-Request-Id", token()[:24])
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if g.prod {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		origin := r.Header.Get("Origin")
		if data && origin != "" && g.origin != "" && origin == g.origin {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			if r.Method == "OPTIONS" && r.Header.Get("Access-Control-Request-Method") != "" {
				w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, DELETE, PATCH")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Api-Key, X-Api-Version")
				w.WriteHeader(204)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}
