package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type pool struct {
	service Service
	specs   []Instance
	breaker Breaker
	mu      sync.Mutex
	nodes   []*node
	cursor  uint64
}
type node struct {
	id, key                  string
	target                   *url.URL
	weight                   int
	transport                *http.Transport
	active                   atomic.Int64
	mu                       sync.Mutex
	state, failures, success int
	until                    time.Time
	breaker                  Breaker
}

func (g *Gateway) allowed(u *url.URL) bool {
	if u == nil {
		return false
	}
	for k, v := range map[string]string{"NF_MGMT": ":8082", "NF_ADMIN": ":8081", "NF_DATA": ":8080"} {
		addr := os.Getenv(k)
		if addr == "" {
			addr = v
		}
		_, p, _ := net.SplitHostPort(addr)
		if p == u.Port() {
			return false
		}
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.Port() != "" && u.User == nil && u.String() == u.Scheme+"://"+u.Host && len(g.rules[u.String()]) > 0
}
func (g *Gateway) permitted(u *url.URL, a netip.Addr) bool {
	a = a.Unmap()
	if a.IsLoopback() {
		return g.lab && !g.prod && a.String() == "127.0.0.1" && u.Hostname() == "127.0.0.1" && (u.Port() == "19001" || u.Port() == "19002")
	}
	if !a.IsGlobalUnicast() || a.IsLinkLocalUnicast() || a.String() == "100.100.100.200" || a.String() == "168.63.129.16" || a.String() == "fd00:ec2::254" {
		return false
	}
	for _, p := range g.rules[u.String()] {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
func (g *Gateway) resolve(ctx context.Context, u *url.URL) ([]netip.Addr, error) {
	if !g.allowed(u) {
		return nil, forbidden
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if e != nil || len(ips) == 0 || len(ips) > 16 {
		return nil, unavailable
	}
	for _, a := range ips {
		if !g.permitted(u, a) {
			return nil, forbidden
		}
	}
	return ips, nil
}
func (g *Gateway) transport(u *url.URL, pinned netip.Addr) *http.Transport {
	return &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, DisableCompression: true, TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 10 * time.Second, IdleConnTimeout: 60 * time.Second, MaxIdleConnsPerHost: 32, MaxConnsPerHost: 128, MaxResponseHeaderBytes: 65536,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !strings.EqualFold(addr, u.Host) {
				return nil, forbidden
			}
			ips, e := g.resolve(ctx, u)
			if e != nil {
				return nil, e
			}
			for _, a := range ips {
				if !pinned.IsValid() || a == pinned {
					return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(a.String(), u.Port()))
				}
			}
			return nil, forbidden
		}}
}
func (g *Gateway) discover(ctx context.Context, s *snapshot) {
	for _, p := range s.pools {
		p.mu.Lock()
		old := map[string]*node{}
		for _, n := range p.nodes {
			old[n.key] = n
		}
		p.mu.Unlock()
		var nodes []*node
		for _, v := range p.specs {
			u, _ := url.Parse(v.URL)
			ips := []netip.Addr{{}}
			if v.DNS {
				var e error
				ips, e = g.resolve(ctx, u)
				if e != nil {
					continue
				}
			}
			for _, a := range ips {
				k := v.ID + "@" + a.String()
				n := old[k]
				if n == nil {
					n = &node{id: v.ID, key: k, target: u, weight: max(1, v.Weight), breaker: p.breaker, transport: g.transport(u, a)}
				}
				delete(old, k)
				nodes = append(nodes, n)
			}
		}
		p.mu.Lock()
		p.nodes = nodes
		p.mu.Unlock()
		for _, n := range old {
			n.transport.CloseIdleConnections()
		}
	}
}
func (n *node) stateNow() int { n.mu.Lock(); defer n.mu.Unlock(); return n.state }
func (n *node) result(now time.Time, ok, probe bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	old := n.state
	if ok {
		if n.state == 0 {
			n.failures = 0
		} else if n.state == 2 && probe {
			n.success++
			if n.success >= n.breaker.Recovery {
				n.state = 0
				n.failures = 0
				n.success = 0
			}
		}
	} else {
		n.failures++
		if n.failures >= n.breaker.Failures || n.state == 2 {
			n.state = 1
			n.until = now.Add(time.Duration(n.breaker.Seconds) * time.Second)
			n.success = 0
		}
	}
	if n.state != old {
		transitions.Inc()
	}
}
func (n *node) probe(ctx context.Context, path string) {
	n.mu.Lock()
	if n.state == 1 {
		if time.Now().Before(n.until) {
			n.mu.Unlock()
			return
		}
		n.state = 2
		transitions.Inc()
	}
	n.mu.Unlock()
	if path == "" {
		path = "/health"
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", n.target.String()+path, nil)
	res, e := n.transport.RoundTrip(r)
	ok := e == nil && res.StatusCode >= 200 && res.StatusCode < 400
	if res != nil {
		res.Body.Close()
	}
	n.result(time.Now(), ok, true)
}
func (p *pool) list() []*node { p.mu.Lock(); defer p.mu.Unlock(); return p.nodes }
func (g *Gateway) checks(ctx context.Context, s *snapshot) {
	var wg sync.WaitGroup
	sem := make(chan bool, 12)
	for _, p := range s.pools {
		for _, n := range p.list() {
			sem <- true
			wg.Go(func() { defer func() { <-sem }(); n.probe(ctx, p.service.Health) })
		}
	}
	wg.Wait()
}
func (p *pool) pick(skip *node) *node {
	p.mu.Lock()
	defer p.mu.Unlock()
	var eligible []*node
	total := 0
	for _, n := range p.nodes {
		if n.stateNow() != 0 || skip == n {
			continue
		}
		eligible = append(eligible, n)
		total += n.weight
	}
	if len(eligible) == 0 {
		return nil
	}
	i := int(p.cursor % uint64(len(eligible)))
	switch p.service.Balance {
	case "least":
		for j, n := range eligible {
			if n.active.Load() < eligible[i].active.Load() {
				i = j
			}
		}
	case "random":
		i = rand.IntN(len(eligible))
	case "weighted":
		x := int(p.cursor % uint64(total))
		for j, n := range eligible {
			x -= n.weight
			if x < 0 {
				i = j
				break
			}
		}
	}
	p.cursor++
	n := eligible[i]
	n.active.Add(1)
	return n
}

type tracked struct {
	io.ReadCloser
	once sync.Once
	n    *node
}

func (b *tracked) Close() error {
	b.once.Do(func() { b.n.active.Add(-1) })
	return b.ReadCloser.Close()
}

type attempts struct {
	p      *pool
	route  *Route
	record *record
}

func (a attempts) RoundTrip(r *http.Request) (*http.Response, error) {
	var prev *node
	for i := 0; ; i++ {
		n := a.p.pick(prev)
		if n == nil && prev != nil {
			n = a.p.pick(nil)
		}
		if n == nil {
			return nil, unavailable
		}
		a.record.Instance = n.id
		q := r.Clone(r.Context())
		q.URL.Host = n.target.Host
		q.URL.Scheme = n.target.Scheme
		q.Host = n.target.Host
		upRequests.WithLabelValues(n.id).Inc()
		ctx, span := otel.Tracer("nexusflow").Start(q.Context(), "upstream", trace.WithSpanKind(trace.SpanKindClient))
		otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(q.Header))
		res, e := n.transport.RoundTrip(q.WithContext(ctx))
		span.End()
		bad := e != nil || res.StatusCode == 502 || res.StatusCode == 503 || res.StatusCode == 504
		if !errors.Is(r.Context().Err(), context.Canceled) {
			n.result(time.Now(), !bad, false)
		}
		if res != nil {
			res.Body = &tracked{ReadCloser: res.Body, n: n}
		} else {
			n.active.Add(-1)
		}
		if !bad || r.Context().Err() != nil || i >= a.route.Retries || (q.Method != "GET" && q.Method != "HEAD") || q.Body != nil && q.Body != http.NoBody {
			return res, e
		}
		if res != nil {
			res.Body.Close()
		}
		prev = n
		retries.Inc()
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(time.Duration(15+rand.IntN(50)) * time.Millisecond):
		}
	}
}
func rules(input string) map[string][]netip.Prefix {
	out := map[string][]netip.Prefix{}
	if input == "" {
		return out
	}
	for _, r := range strings.Split(input, ",") {
		u, v, _ := strings.Cut(r, "=")
		p, e := netip.ParsePrefix(v)
		if e != nil || p.Bits() == 0 {
			panic(fmt.Sprintf("invalid network rule for %s", u))
		}
		out[u] = append(out[u], p)
	}
	return out
}
