package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	resinfo "go.opentelemetry.io/otel/sdk/resource"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"time"
)

func counter(s string) prometheus.Counter {
	return promauto.NewCounter(prometheus.CounterOpts{Name: "nexusflow_" + s, Help: s})
}
func vector(s string, labels ...string) *prometheus.CounterVec {
	return promauto.NewCounterVec(prometheus.CounterOpts{Name: "nexusflow_" + s, Help: s}, labels)
}
func gauge(s string) *prometheus.GaugeVec {
	return promauto.NewGaugeVec(prometheus.GaugeOpts{Name: "nexusflow_" + s, Help: s}, []string{"instance_id"})
}

var (
	requests    = vector("http_requests_total", "route", "status")
	duration    = promauto.NewHistogram(prometheus.HistogramOpts{Name: "nexusflow_http_request_duration_seconds", Help: "Proxy duration including streaming", Buckets: []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2, 5, 10, 30, 120}})
	health      = gauge("upstream_health")
	breaker     = gauge("circuit_breaker_state")
	rejected    = counter("rate_limit_rejected_total")
	hits        = counter("cache_hits_total")
	misses      = counter("cache_misses_total")
	bypass      = counter("cache_bypass_total")
	transitions = counter("circuit_transitions_total")
	retries     = counter("retries_total")
	dropped     = counter("dropped_telemetry_total")
	upRequests  = vector("upstream_requests_total", "instance_id")
	depErrors   = vector("dependency_errors_total", "dependency")
	lag         = promauto.NewGauge(prometheus.GaugeOpts{Name: "nexusflow_config_lag", Help: "Unapplied revisions"})
	saturated   = promauto.NewGauge(prometheus.GaugeOpts{Name: "nexusflow_database_saturated", Help: "No idle connections at pool capacity"})
	inflight    = promauto.NewGauge(prometheus.GaugeOpts{Name: "nexusflow_in_flight", Help: "Current requests"})
)

func Tracing(ctx context.Context, name string) func() {
	otel.SetTextMapPropagator(propagation.TraceContext{})
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		otel.SetTracerProvider(sdk.NewTracerProvider(sdk.WithSampler(sdk.NeverSample())))
		return func() {}
	}
	e, err := otlptracehttp.New(ctx, otlptracehttp.WithTimeout(2*time.Second))
	if err != nil {
		panic("trace exporter")
	}
	os.Setenv("OTEL_SERVICE_NAME", name)
	res, _ := resinfo.New(ctx, resinfo.WithFromEnv())
	p := sdk.NewTracerProvider(sdk.WithResource(res), sdk.WithSampler(sdk.ParentBased(sdk.TraceIDRatioBased(0.1))), sdk.WithBatcher(e, sdk.WithMaxQueueSize(512)))
	otel.SetTracerProvider(p)
	return func() { c, end := context.WithTimeout(context.Background(), 3*time.Second); defer end(); p.Shutdown(c) }
}

type record struct {
	Request, Trace, Route, Instance, Cache string
	Status                                 int
	Latency                                float64
}

func (g *Gateway) record(r *record) {
	requests.WithLabelValues(r.Route, strconv.Itoa(r.Status)).Inc()
	duration.Observe(r.Latency / 1000)
	if r.Cache == "bypass" {
		bypass.Inc()
	}
	if r.Status < 400 && rand.Float64() > 0.25 {
		return
	}
	select {
	case g.records <- *r:
	default:
		dropped.Inc()
	}
}
func (g *Gateway) writer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case v := <-g.records:
			if os.Getenv("NF_LOKI") != "" {
				select {
				case g.logQueue <- v:
				default:
					dropped.Inc()
				}
			}
			slog.Info("request", "request_id", v.Request, "trace_id", v.Trace, "route", v.Route, "instance", v.Instance, "status", v.Status, "latency_ms", v.Latency)
			c, end := context.WithTimeout(ctx, time.Second)
			_, e := g.db.Exec(c, "insert into request_logs(request_id,trace_id,route,instance,status,latency_ms,cache) values($1,$2,$3,$4,$5,$6,$7)", v.Request, v.Trace, v.Route, v.Instance, v.Status, v.Latency, v.Cache)
			end()
			if e != nil {
				dropped.Inc()
			}
		}
	}
}
func (g *Gateway) health() map[string]any {
	s := g.current.Load()
	out := []map[string]any{}
	for _, p := range s.pools {
		for _, n := range p.list() {
			state := n.stateNow()
			v := 0.
			if state == 0 {
				v = 1
			}
			health.WithLabelValues(n.id).Set(v)
			breaker.WithLabelValues(n.id).Set(float64(state))
			out = append(out, map[string]any{"service": p.service.ID, "instance": n.id, "active": n.active.Load(), "state": []string{"closed", "open", "half-open"}[state]})
		}
	}
	lag.Set(float64(g.desired.Load() - s.rev))
	stat := g.db.Stat()
	saturated.Set(0)
	if stat.AcquiredConns() == stat.MaxConns() {
		saturated.Set(1)
	}
	return map[string]any{"instances": out, "desired": g.desired.Load(), "applied": s.rev, "stale_seconds": time.Now().Unix() - g.checked.Load()}
}
func (g *Gateway) logs(w http.ResponseWriter, r *http.Request, kind string) error {
	n, o := page(r)
	q := r.URL.Query()
	table, cols := "request_logs", "*"
	switch kind {
	case "revisions":
		table = "configuration_revisions"
		cols = "id,created"
	case "audit-logs":
		table = "audit_logs"
	}
	sql := "select row_to_json(t) from (select " + cols + " from " + table + " where true "
	args := []any{n, o}
	if table == "request_logs" {
		sql += " and ($3='' or route=$3) and ($4='' or request_id=$4) and at>now()-make_interval(mins=>$5)"
		args = append(args, q.Get("route"), q.Get("request_id"), minutes(r))
	}
	rows, e := g.db.Query(r.Context(), sql+" order by id desc limit $1 offset $2) t", args...)
	if e != nil {
		return e
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var b []byte
		if e := rows.Scan(&b); e != nil {
			return e
		}
		out = append(out, b)
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	reply(w, out)
	return nil
}
func minutes(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("minutes"))
	if n == 0 {
		return 60
	}
	return min(10080, max(n, 1))
}
func (g *Gateway) observe(w http.ResponseWriter, r *http.Request, u User) error {
	switch resource(r) {
	case "health":
		reply(w, g.health())
		return nil
	case "events":
		select {
		case g.streams <- true:
			defer func() { <-g.streams }()
		default:
			return unavailable
		}
		w.Header().Set("Content-Type", "text/event-stream")
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for i := 0; i < 20; i++ {
			fmt.Fprintf(w, "data: %d\n\n", g.current.Load().rev)
			http.NewResponseController(w).Flush()
			select {
			case <-t.C:
			case <-r.Context().Done():
				return nil
			}
		}
		return nil
	case "audit-logs":
		if u.Role != "admin" {
			return forbidden
		}
		return g.logs(w, r, "audit-logs")
	case "request-logs":
		return g.logs(w, r, "request-logs")
	}
	view := r.PathValue("view")
	group := "date_trunc('minute',at)"
	switch view {
	case "totals":
		reply(w, map[string]any{"metrics": aggregate(r.Context(), minutes(r))})
		return nil
	case "routes":
		group = "route"
	case "upstreams":
		group = "instance"
	case "errors":
		group = "status"
	case "overview":
		group = "'all'::text"
	case "requests", "latency":
	default:
		return missing
	}
	sql := "select row_to_json(t) from (select " + group + " as bucket,count(*) as requests,count(*) filter(where status>=400) as errors,count(*) filter(where status=429) as limited,avg(latency_ms) as avg_ms,percentile_cont(array[0.5,0.95,0.99]) within group(order by latency_ms) as percentiles_ms,count(*) filter(where cache='hit') as hits,count(*) filter(where cache='miss') as misses from request_logs where at>now()-make_interval(mins=>$1) group by 1 order by 1 desc limit 240) t"
	rows, e := g.db.Query(r.Context(), sql, minutes(r))
	if e != nil {
		return e
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var b []byte
		if e = rows.Scan(&b); e != nil {
			return e
		}
		out = append(out, b)
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	reply(w, out)
	return nil
}
