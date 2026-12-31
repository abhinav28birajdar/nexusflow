package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"net/http"
	"os"
	"strconv"
	"time"
)

// Only propagate trace identifiers. Never attach the request URL, query or headers.
func TraceHTTP(name string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if name == "demo" {
			ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.HeaderCarrier(r.Header))
		}
		ctx, span := otel.Tracer("nexusflow").Start(ctx, name, trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()
		w.Header().Set("X-Trace-Id", span.SpanContext().TraceID().String())
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
func (g *Gateway) publishLogs(ctx context.Context) {
	endpoint := os.Getenv("NF_LOKI")
	if endpoint == "" {
		return
	}
	client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for {
		select {
		case <-ctx.Done():
			return
		case rec := <-g.logQueue:
			b, _ := json.Marshal(rec)
			data, _ := json.Marshal(map[string]any{"streams": []any{map[string]any{"stream": map[string]string{"app": "nexusflow"}, "values": [][]string{{strconv.FormatInt(time.Now().UnixNano(), 10), string(b)}}}}})
			req, e := http.NewRequestWithContext(ctx, "POST", endpoint+"/loki/api/v1/push", bytes.NewReader(data))
			if e != nil {
				dropped.Inc()
				continue
			}
			req.Header.Set("Content-Type", "application/json")
			res, e := client.Do(req)
			if e != nil || res.StatusCode >= 300 {
				dropped.Inc()
			}
			if res != nil {
				res.Body.Close()
			}
		}
	}
}
