package gateway

import (
	"context"
	"crypto/ed25519"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Gateway struct {
	db                       *pgxpool.Pool
	quota, cache             *redis.Client
	current                  atomic.Pointer[snapshot]
	reload, abuseMu          sync.Mutex
	desired, checked         atomic.Int64
	hashing, fills, streams  chan bool
	records                  chan record
	logQueue                 chan record
	prod, lab                bool
	origin, issuer, audience string
	trust                    map[string]ed25519.PublicKey
	rules                    map[string][]netip.Prefix
	abuse                    map[string]int
	minute                   int64
}

func env(k, v string) string {
	if s := os.Getenv(k); s != "" {
		return s
	}
	return v
}
func Secret(k string) string {
	if p := os.Getenv(k + "_FILE"); p != "" {
		b, e := os.ReadFile(p)
		if e != nil {
			log.Fatal("cannot read ", k)
		}
		return strings.TrimSpace(string(b))
	}
	return os.Getenv(k)
}
func Database(ctx context.Context) *pgxpool.Pool {
	s := Secret("DATABASE_URL")
	if s == "" {
		log.Fatal("DATABASE_URL required")
	}
	c, e := pgxpool.ParseConfig(s)
	if e != nil {
		log.Fatal("invalid database configuration")
	}
	c.MaxConns = 24
	c.ConnConfig.ConnectTimeout = 2 * time.Second
	p, e := pgxpool.NewWithConfig(ctx, c)
	if e != nil {
		log.Fatal("database initialization failed")
	}
	return p
}
func (g *Gateway) attempt(ip string) bool {
	g.abuseMu.Lock()
	defer g.abuseMu.Unlock()
	n := time.Now().Unix() / 60
	if g.minute != n {
		g.minute = n
		g.abuse = map[string]int{}
	}
	if len(g.abuse) >= 4096 {
		return false
	}
	g.abuse[ip]++
	return g.abuse[ip] <= 30
}
func (g *Gateway) listen(ctx context.Context) {
	for ctx.Err() == nil {
		c, e := g.db.Acquire(ctx)
		if e == nil {
			_, e = c.Exec(ctx, "listen revisions")
			for e == nil && ctx.Err() == nil {
				deadline, done := context.WithTimeout(ctx, 4*time.Second)
				g.refresh(deadline)
				done()
				_, e = c.Conn().WaitForNotification(ctx)
			}
			c.Release()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
func (g *Gateway) worker(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c, stop := context.WithTimeout(ctx, 2*time.Second)
			if g.refresh(c) != nil {
				depErrors.WithLabelValues("database").Inc()
			}
			if i%60 == 0 {
				for _, q := range []string{"delete from sessions where until_at<now()", "delete from request_logs where at<now()-interval '7 days' or id<(select max(id)-100000 from request_logs)", "delete from audit_logs where at<now()-interval '365 days'"} {
					g.db.Exec(c, q)
				}
			}
			stop()
		}
	}
}
func (g *Gateway) probeLoop(ctx context.Context) {
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(1800+rand.IntN(400)) * time.Millisecond):
		}
		s := g.current.Load()
		if s != nil {
			if i%5 == 4 {
				g.discover(ctx, s)
			}
			g.checks(ctx, s)
		}
	}
}
func (g *Gateway) management() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]bool{"alive": true}) })
	m.HandleFunc("GET /ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		s := g.current.Load()
		db := g.db.Ping(ctx) == nil
		q := g.quota.Ping(ctx).Err() == nil
		c := g.cache.Ping(ctx).Err() == nil
		ready := s != nil && db && time.Now().Unix()-g.checked.Load() <= 15 && g.desired.Load() == s.rev && (q || len(s.Limits) == 0)
		if !ready {
			w.WriteHeader(503)
		}
		reply(w, map[string]bool{"ready": ready, "postgres": db, "quota": q, "cache": c})
	})
	m.Handle("GET /metrics", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { g.health(); promhttp.Handler().ServeHTTP(w, r) }))
	return m
}
func Run(ctx context.Context) error {
	p := Database(ctx)
	defer p.Close()
	if mode := os.Getenv("NF_ENV"); mode != "" && mode != "production" && mode != "development" {
		log.Fatal("unknown NF_ENV")
	}
	g := &Gateway{db: p, hashing: make(chan bool, 4), fills: make(chan bool, 16), streams: make(chan bool, 64), records: make(chan record, 1024), logQueue: make(chan record, 256), prod: os.Getenv("NF_ENV") == "production", lab: os.Getenv("NF_LAB") == "1", origin: os.Getenv("NF_CORS"), issuer: env("JWT_ISSUER", "nexusflow"), audience: env("JWT_AUDIENCE", "gateway"), trust: parseTrust(os.Getenv("JWT_KEYS")), rules: rules(os.Getenv("UPSTREAM_RULES"))}
	pw := Secret("REDIS_PASSWORD")
	if g.prod && (pw == "" || len(g.rules) == 0 || os.Getenv("TLS_CERT") == "" || os.Getenv("TLS_KEY") == "" || g.lab) {
		log.Fatal("production requires Redis password, TLS and upstream rules")
	}
	client := func(k string) *redis.Client {
		addr := os.Getenv(k)
		if addr == "" {
			log.Fatal(k, " required")
		}
		return redis.NewClient(&redis.Options{Addr: addr, Password: pw, MaxRetries: -1, DialTimeout: 500 * time.Millisecond, ReadTimeout: 500 * time.Millisecond, WriteTimeout: 500 * time.Millisecond, PoolSize: 64, MaxActiveConns: 96, PoolTimeout: time.Second, ContextTimeoutEnabled: true})
	}
	if os.Getenv("REDIS_ADDR") == os.Getenv("CACHE_ADDR") {
		log.Fatal("use separate cache and quota servers")
	}
	g.quota = client("REDIS_ADDR")
	g.cache = client("CACHE_ADDR")
	defer g.quota.Close()
	defer g.cache.Close()
	for i := 0; ; i++ {
		if e := g.refresh(ctx); e == nil {
			break
		} else if i >= 12 || ctx.Err() != nil {
			return e
		}
		time.Sleep(time.Second)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for _, f := range []func(context.Context){g.worker, g.listen, g.probeLoop, g.writer, g.publishLogs} {
		wg.Go(func() { f(ctx) })
	}
	var servers []*http.Server
	errs := make(chan error, 3)
	for i, h := range []http.Handler{TraceHTTP("gateway", http.HandlerFunc(g.data)), g.admin(), g.management()} {
		addr := []string{env("NF_DATA", "127.0.0.1:8080"), env("NF_ADMIN", "127.0.0.1:8081"), env("NF_MGMT", "127.0.0.1:8082")}[i]
		if _, _, e := net.SplitHostPort(addr); e != nil {
			return e
		}
		srv := &http.Server{Addr: addr, Handler: g.guard(h, i == 0), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 125 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32768}
		servers = append(servers, srv)
		go func() {
			if g.prod && i != 2 {
				errs <- srv.ListenAndServeTLS(os.Getenv("TLS_CERT"), os.Getenv("TLS_KEY"))
			} else {
				errs <- srv.ListenAndServe()
			}
		}()
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	cancel()
	stop, end := context.WithTimeout(context.Background(), 25*time.Second)
	defer end()
	for _, s := range servers {
		if s.Shutdown(stop) != nil {
			s.Close()
		}
	}
	wg.Wait()
	return err
}
