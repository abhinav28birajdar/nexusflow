package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

type Config struct {
	Services  []Service  `json:"services"`
	Instances []Instance `json:"instances"`
	Routes    []Route    `json:"routes"`
	Limits    []Limit    `json:"rate_limits"`
	Caches    []Cache    `json:"cache"`
	Breakers  []Breaker  `json:"circuit_breakers"`
}
type Service struct {
	ID      string `json:"id,omitempty"`
	Balance string `json:"balance,omitempty"`
	Health  string `json:"health,omitempty"`
}
type Instance struct {
	ID      string `json:"id,omitempty"`
	Service string `json:"service,omitempty"`
	URL     string `json:"url,omitempty"`
	Weight  int    `json:"weight,omitempty"`
	DNS     bool   `json:"dns,omitempty"`
}
type Route struct {
	ID       string            `json:"id,omitempty"`
	Service  string            `json:"service,omitempty"`
	Host     string            `json:"host,omitempty"`
	Path     string            `json:"path,omitempty"`
	Exact    bool              `json:"exact,omitempty"`
	Disabled bool              `json:"disabled,omitempty"`
	Methods  []string          `json:"methods,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	Version  string            `json:"version,omitempty"`
	Priority int               `json:"priority,omitempty"`
	Scope    string            `json:"scope,omitempty"`
	Public   bool              `json:"public,omitempty"`
	Rewrite  string            `json:"rewrite,omitempty"`
	Set      map[string]string `json:"set,omitempty"`
	Remove   []string          `json:"remove,omitempty"`
	Query    map[string]string `json:"query,omitempty"`
	Fields   map[string]string `json:"fields,omitempty"`
	Timeout  int               `json:"timeout_ms,omitempty"`
	Retries  int               `json:"retries,omitempty"`
}
type Limit struct {
	ID     string `json:"id,omitempty"`
	Route  string `json:"route,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Scope  string `json:"scope,omitempty"`
	Count  int    `json:"count,omitempty"`
	Window int    `json:"window,omitempty"`
	Burst  int    `json:"burst,omitempty"`
}
type Cache struct {
	ID    string `json:"id,omitempty"`
	Route string `json:"route,omitempty"`
	TTL   int    `json:"ttl,omitempty"`
}
type Breaker struct {
	ID       string `json:"id,omitempty"`
	Service  string `json:"service,omitempty"`
	Failures int    `json:"failures,omitempty"`
	Recovery int    `json:"recovery,omitempty"`
	Seconds  int    `json:"seconds,omitempty"`
}
type snapshot struct {
	Config
	rev     int64
	pools   map[string]*pool
	cache   map[string]Cache
	ordered []Route
}

var idRE = regexp.MustCompile("^[a-z][a-z0-9_-]{0,47}$")
var hostRE = regexp.MustCompile("^[a-z0-9][a-z0-9.-]{0,252}$")
var versionRE = regexp.MustCompile("^[A-Za-z0-9._-]{0,64}$")
var pathRE = regexp.MustCompile("^/[a-zA-Z0-9/_-]*$")
var hdrRE = regexp.MustCompile("^[A-Za-z][A-Za-z0-9-]*$")

func safeHeader(k string) bool {
	k = strings.ToLower(k)
	return hdrRE.MatchString(k) && strings.HasPrefix(k, "x-") && !internalHeader(k)
}
func clean(v string) bool     { return !strings.ContainsAny(v, "\r\n\x00") && len(v) <= 2048 }
func validPath(p string) bool { return pathRE.MatchString(p) && !strings.Contains(p, "//") }
func score(r Route) int {
	v := len(r.Headers)
	if r.Version != "" {
		v++
	}
	return v
}
func higher(a, b Route) bool {
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if (a.Host == "") != (b.Host == "") {
		return a.Host != ""
	}
	if len(a.Path) != len(b.Path) {
		return len(a.Path) > len(b.Path)
	}
	if a.Exact != b.Exact {
		return a.Exact
	}
	if score(a) != score(b) {
		return score(a) > score(b)
	}
	return a.ID < b.ID
}
func conflict(a, b Route) bool {
	if a.Disabled || b.Disabled || a.Host != b.Host || a.Path != b.Path || a.Exact != b.Exact || a.Priority != b.Priority || score(a) != score(b) || a.Version != "" && b.Version != "" && a.Version != b.Version {
		return false
	}
	for k, v := range a.Headers {
		if w, ok := b.Headers[k]; ok && w != v {
			return false
		}
	}
	for _, m := range a.Methods {
		if slices.Contains(b.Methods, m) {
			return true
		}
	}
	return false
}
func (s *snapshot) match(r *http.Request) (*Route, string) {
	host := r.Host
	if h, _, e := net.SplitHostPort(host); e == nil {
		host = h
	}
	var allow []string
next:
	for i := range s.ordered {
		a := &s.ordered[i]
		if a.Disabled || a.Host != "" && !strings.EqualFold(a.Host, host) || a.Version != "" && a.Version != r.Header.Get("X-Api-Version") {
			continue
		}
		p := r.URL.Path
		if p != a.Path && (a.Exact || !strings.HasPrefix(p, strings.TrimSuffix(a.Path, "/")+"/")) {
			continue
		}
		for k, v := range a.Headers {
			if r.Header.Get(k) != v {
				continue next
			}
		}
		if slices.Contains(a.Methods, r.Method) {
			return a, ""
		}
		allow = append(allow, a.Methods...)
	}
	return nil, strings.Join(allow, ", ")
}
func (g *Gateway) compile(c Config, rev int64) (*snapshot, error) {
	s := &snapshot{Config: c, rev: rev, pools: map[string]*pool{}, cache: map[string]Cache{}, ordered: slices.Clone(c.Routes)}
	if len(c.Routes) > 512 || len(c.Instances) > 256 || len(c.Limits) > 256 || len(c.Services) > 128 {
		return nil, errors.New("configuration limit")
	}
	ids := map[string]bool{}
	unique := func(group, id string) bool {
		if !idRE.MatchString(id) || ids[group+id] {
			return false
		}
		ids[group+id] = true
		return true
	}
	for _, a := range c.Services {
		if !unique("s", a.ID) || !slices.Contains([]string{"", "round_robin", "weighted", "least", "random"}, a.Balance) || a.Health != "" && !validPath(a.Health) {
			return nil, fmt.Errorf("invalid service %q", a.ID)
		}
		s.pools[a.ID] = &pool{service: a, breaker: Breaker{Failures: 3, Recovery: 2, Seconds: 5}}
	}
	for _, b := range c.Breakers {
		p := s.pools[b.Service]
		if !unique("b", b.ID) || !unique("bs:", b.Service) || p == nil || b.Failures < 1 || b.Recovery < 1 || b.Seconds < 1 || b.Seconds > 3600 {
			return nil, errors.New("invalid breaker")
		}
		p.breaker = b
	}
	for _, a := range c.Instances {
		p := s.pools[a.Service]
		u, e := url.Parse(a.URL)
		if e != nil || p == nil || !unique("i", a.ID) || a.Weight < 0 || a.Weight > 100 || !g.allowed(u) || ids["url"+a.Service+a.URL] {
			return nil, errors.New("invalid or unapproved instance")
		}
		if ip, e := netip.ParseAddr(u.Hostname()); e == nil && !g.permitted(u, ip) {
			return nil, errors.New("denied address")
		}
		ids["url"+a.Service+a.URL] = true
		p.specs = append(p.specs, a)
	}
	for i, r := range c.Routes {
		if len(r.Headers) > 16 || len(r.Query) > 32 || len(r.Set) > 32 || len(r.Fields) > 32 || len(r.Methods) > 7 || len(r.Path) > 2048 {
			return nil, errors.New("too many route fields")
		}
		if !unique("r", r.ID) || s.pools[r.Service] == nil || !validPath(r.Path) || r.Rewrite != "" && !validPath(r.Rewrite) || r.Host != "" && !hostRE.MatchString(r.Host) || len(r.Methods) == 0 || r.Timeout < 0 || r.Timeout > 120000 || r.Retries < 0 || r.Retries > 2 || !versionRE.MatchString(r.Version) || r.Public != (r.Scope == "") || !r.Public && !idRE.MatchString(r.Scope) {
			return nil, fmt.Errorf("invalid route %q, check service, path, methods and scope", r.ID)
		}
		for _, m := range r.Methods {
			if !slices.Contains([]string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}, m) {
				return nil, errors.New("invalid method")
			}
		}
		for _, h := range []map[string]string{r.Headers, r.Set} {
			for k, v := range h {
				if !safeHeader(k) || k != http.CanonicalHeaderKey(k) || !clean(v) || v == "" || k == "X-Api-Version" {
					return nil, errors.New("use canonical custom headers")
				}
			}
		}
		for _, k := range r.Remove {
			if !safeHeader(k) {
				return nil, errors.New("protected header")
			}
		}
		for _, a := range c.Routes[:i] {
			if conflict(a, r) {
				return nil, fmt.Errorf("ambiguous routes %s and %s", a.ID, r.ID)
			}
		}
	}
	for _, l := range c.Limits {
		if !unique("l", l.ID) || l.Route != "" && !ids["r"+l.Route] || !slices.Contains([]string{"fixed", "sliding", "token"}, l.Kind) || !slices.Contains([]string{"global", "route", "ip", "key", "user"}, l.Scope) || l.Count < 1 || l.Count > 10000 || l.Window < 1 || l.Window > 86400 || l.Burst < 0 || l.Burst > 10000 {
			return nil, errors.New("invalid rate policy")
		}
	}
	for _, a := range c.Caches {
		if !unique("c", a.ID) || !ids["r"+a.Route] || a.TTL < 1 || a.TTL > 3600 || s.cache[a.Route].ID != "" {
			return nil, errors.New("invalid cache policy")
		}
		for _, r := range c.Routes {
			if r.ID == a.Route && (!r.Public || len(r.Fields) > 0) {
				return nil, errors.New("only public GET routes support caching")
			}
		}
		s.cache[a.Route] = a
	}
	sort.Slice(s.ordered, func(i, j int) bool { return higher(s.ordered[i], s.ordered[j]) })
	return s, nil
}
func (g *Gateway) refresh(ctx context.Context) error {
	g.reload.Lock()
	defer g.reload.Unlock()
	var rev int64
	if e := g.db.QueryRow(ctx, "select revision from gateway_settings").Scan(&rev); e != nil {
		return e
	}
	g.desired.Store(rev)
	if old := g.current.Load(); old == nil || old.rev != rev {
		var c Config
		if e := g.db.QueryRow(ctx, "select config from configuration_revisions where id=$1", rev).Scan(&c); e != nil {
			return e
		}
		s, e := g.compile(c, rev)
		if e != nil {
			return e
		}
		g.discover(ctx, s)
		g.current.Store(s)
		if old != nil {
			for _, p := range old.pools {
				for _, n := range p.list() {
					n.transport.CloseIdleConnections()
					health.DeleteLabelValues(n.id)
					breaker.DeleteLabelValues(n.id)
				}
			}
		}
	}
	g.checked.Store(time.Now().Unix())
	return nil
}
func save(ctx context.Context, tx pgx.Tx, c Config, rev int64) error {
	tables := []string{"upstream_services", "upstream_instances", "gateway_routes", "rate_limit_policies", "cache_policies", "circuit_breaker_configs"}
	for i := len(tables) - 1; i >= 0; i-- {
		if _, e := tx.Exec(ctx, "DELETE FROM "+tables[i]); e != nil {
			return e
		}
	}
	for i, list := range []any{c.Services, c.Instances, c.Routes, c.Limits, c.Caches, c.Breakers} {
		b, e := json.Marshal(list)
		if e != nil {
			return e
		}
		if string(b) == "null" {
			continue
		}
		if _, e = tx.Exec(ctx, "INSERT INTO "+tables[i]+"(id,spec) SELECT item->>'id',item FROM jsonb_array_elements($1::jsonb) AS item", b); e != nil {
			return e
		}
	}
	if _, e := tx.Exec(ctx, "insert into configuration_revisions(id,config) values($1,$2)", rev, c); e != nil {
		return e
	}
	if _, e := tx.Exec(ctx, "update gateway_settings set revision=$1", rev); e != nil {
		return e
	}
	_, e := tx.Exec(ctx, "select pg_notify('revisions',$1)", fmt.Sprint(rev))
	return e
}
