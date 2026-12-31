package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type statusError struct {
	status  int
	message string
}

func (e statusError) Error() string { return e.message }
func bad(m string) error            { return statusError{422, m} }

var unauthorized = statusError{401, "authentication required"}
var forbidden = statusError{403, "forbidden"}
var unavailable = statusError{503, "dependency unavailable"}
var missing = statusError{404, "not found"}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, e error) {
	var se statusError
	var pg *pgconn.PgError
	if !errors.As(e, &se) {
		se = unavailable
		if errors.Is(e, pgx.ErrNoRows) {
			se = missing
		} else if errors.As(e, &pg) && pg.Code == "23505" {
			se = statusError{409, "already exists"}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(se.status)
	reply(w, map[string]any{"status": se.status, "message": se.message, "code": strings.ReplaceAll(strings.ToLower(http.StatusText(se.status)), " ", "_"), "request_id": w.Header().Get("X-Request-Id")})
}
func audit(ctx context.Context, tx pgx.Tx, user, action, id string, rev int64, req string) error {
	_, e := tx.Exec(ctx, "insert into audit_logs(actor,action,resource,revision,request_id) values($1,$2,$3,$4,$5)", user, action, id, rev, req)
	return e
}
func page(r *http.Request) (int, int) {
	q := r.URL.Query()
	n, _ := strconv.Atoi(q.Get("limit"))
	o, _ := strconv.Atoi(q.Get("offset"))
	if n == 0 {
		n = 50
	}
	return min(100, max(1, n)), min(100000, max(o, 0))
}
func listing(w http.ResponseWriter, id string, arr []any) error {
	if id == "" {
		reply(w, arr)
	} else if len(arr) > 0 {
		reply(w, arr[0])
	} else {
		return missing
	}
	return nil
}
func tag(rev int64) string { return fmt.Sprintf("\"%d\"", rev) }
func resource(r *http.Request) string {
	if r.PathValue("service") != "" {
		return "instances"
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	p = strings.TrimPrefix(p, "policies/")
	v, _, _ := strings.Cut(p, "/")
	return v
}
func owner(v any, c *Config) string {
	switch a := v.(type) {
	case Service:
		return a.ID
	case Instance:
		return a.Service
	case Route:
		return a.Service
	case Breaker:
		return a.Service
	case Cache:
		for _, r := range c.Routes {
			if r.ID == a.Route {
				return r.Service
			}
		}
	case Limit:
		for _, r := range c.Routes {
			if r.ID == a.Route {
				return r.Service
			}
		}
	}
	return ""
}
func can(u User, v any, c *Config) bool {
	return u.Role == "admin" || u.Role == "viewer" || owner(v, c) == u.Scope
}
func edit[T any](w http.ResponseWriter, r *http.Request, u User, c *Config, items *[]T, getID func(T) string) (any, error) {
	id, service := r.PathValue("id"), r.PathValue("service")
	arr := []any{}
	idx := -1
	for i, v := range *items {
		if service != "" && owner(v, c) != service || !can(u, v, c) {
			continue
		}
		if id == "" || id == getID(v) {
			idx = i
			arr = append(arr, v)
		}
	}
	if id != "" && idx < 0 {
		return nil, missing
	}
	if r.Method == "GET" {
		if id == "" {
			n, o := page(r)
			arr = arr[min(o, len(arr)):min(o+n, len(arr))]
		}
		return nil, listing(w, id, arr)
	}
	if r.Method == "DELETE" {
		*items = slices.Delete(*items, idx, idx+1)
		return map[string]string{"id": id}, nil
	}
	var v T
	if op := r.PathValue("action"); op != "" {
		if op != "enable" && op != "disable" {
			return nil, missing
		}
		v = (*items)[idx]
		any(&v).(*Route).Disabled = op == "disable"
	} else if e := decode(r, &v); e != nil {
		return nil, e
	}
	if service != "" {
		any(&v).(*Instance).Service = service
	}
	if !can(u, v, c) {
		return nil, forbidden
	}
	if id != "" {
		if id != getID(v) {
			return nil, bad("immutable id")
		}
		(*items)[idx] = v
	} else {
		*items = append(*items, v)
	}
	return v, nil
}
func change(w http.ResponseWriter, r *http.Request, u User, c *Config) (any, error) {
	switch resource(r) {
	case "services":
		return edit(w, r, u, c, &c.Services, func(v Service) string { return v.ID })
	case "instances":
		return edit(w, r, u, c, &c.Instances, func(v Instance) string { return v.ID })
	case "routes":
		return edit(w, r, u, c, &c.Routes, func(v Route) string { return v.ID })
	case "rate-limits":
		return edit(w, r, u, c, &c.Limits, func(v Limit) string { return v.ID })
	case "cache":
		return edit(w, r, u, c, &c.Caches, func(v Cache) string { return v.ID })
	case "circuit-breakers":
		return edit(w, r, u, c, &c.Breakers, func(v Breaker) string { return v.ID })
	}
	return nil, missing
}
func (g *Gateway) configuration(w http.ResponseWriter, r *http.Request, u User) error {
	ctx := r.Context()
	id := r.PathValue("id")
	config := resource(r) == "config"
	if config && u.Role != "admin" {
		return forbidden
	}
	if r.Method == "GET" {
		s := g.current.Load()
		if s == nil {
			return unavailable
		}
		w.Header().Set("ETag", tag(s.rev))
		if config {
			if strings.HasSuffix(r.URL.Path, "/revisions") {
				return g.logs(w, r, "revisions")
			}
			reply(w, s.Config)
			return nil
		}
		_, e := change(w, r, u, &s.Config)
		return e
	}
	var result any
	var rev int64
	e := pgx.BeginFunc(ctx, g.db, func(tx pgx.Tx) error {
		var c Config
		if e := tx.QueryRow(ctx, "select revision,config from gateway_settings join configuration_revisions on id=revision for update of gateway_settings").Scan(&rev, &c); e != nil {
			return e
		}
		if r.Header.Get("If-Match") != tag(rev) {
			return statusError{412, "reload the current revision"}
		}
		op := r.Method + " " + resource(r) + " " + r.PathValue("action")
		switch {
		case config && id != "":
			n, e := strconv.ParseInt(id, 10, 64)
			if e != nil {
				return missing
			}
			if e = tx.QueryRow(ctx, "select config from configuration_revisions where id=$1", n).Scan(&c); e != nil {
				return e
			}
			op = "rollback"
		case config:
			c = Config{}
			if e := decode(r, &c); e != nil {
				return e
			}
		case r.PathValue("action") == "purge":
			for _, v := range c.Routes {
				if v.ID == id && can(u, v, &c) {
					if e := g.invalidate(ctx, v.Service); e != nil {
						return unavailable
					}
					result = map[string]string{"purged": id}
					return audit(ctx, tx, u.ID, op, id, rev, w.Header().Get("X-Request-Id"))
				}
			}
			return missing
		default:
			var e error
			result, e = change(w, r, u, &c)
			if e != nil {
				return e
			}
		}
		if _, e := g.compile(c, rev+1); e != nil {
			return bad(e.Error())
		}
		if strings.HasSuffix(r.URL.Path, "/validate") {
			result = map[string]bool{"valid": true}
			return nil
		}
		rev++
		if result == nil {
			result = map[string]int64{"revision": rev}
		}
		if id == "" {
			b, _ := json.Marshal(result)
			var ref struct{ ID string }
			json.Unmarshal(b, &ref)
			id = ref.ID
		}
		if e := save(ctx, tx, c, rev); e != nil {
			return e
		}
		return audit(ctx, tx, u.ID, op, id, rev, w.Header().Get("X-Request-Id"))
	})
	if e != nil {
		return e
	}
	if e = g.refresh(ctx); e != nil {
		return e
	}
	w.Header().Set("ETag", tag(rev))
	reply(w, result)
	return nil
}
func (g *Gateway) admin() http.Handler {
	m := http.NewServeMux()
	type handler func(http.ResponseWriter, *http.Request, User) error
	bind := func(pattern string, f handler) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			u, e := g.session(r)
			if e == nil && u.Role == "viewer" && r.Method != "GET" {
				e = forbidden
			}
			if e == nil {
				e = f(w, r, u)
			}
			if e != nil {
				fail(w, e)
			}
		})
	}
	for _, base := range []string{"services", "services/{service}/instances", "routes", "policies/cache", "policies/rate-limits", "policies/circuit-breakers"} {
		for _, op := range []string{"GET", "POST", "PUT", "DELETE"} {
			p := op + " /api/v1/" + base
			if op == "GET" || op == "POST" {
				bind(p, g.configuration)
			}
			if op != "POST" {
				bind(p+"/{id}", g.configuration)
			}
		}
	}
	for _, p := range []string{"POST routes/{id}/{action}", "GET config", "PUT config", "GET config/revisions", "POST config/validate", "POST config/revisions/{id}/rollback"} {
		bind(strings.Replace(p, " ", " /api/v1/", 1), g.configuration)
	}
	bind("GET /api/v1/auth/me", func(w http.ResponseWriter, r *http.Request, u User) error { reply(w, u); return nil })
	for _, p := range []string{"GET users", "GET users/{id}", "POST users", "PUT users/{id}", "DELETE users/{id}", "GET keys", "GET keys/{id}", "POST keys", "DELETE keys/{id}", "POST keys/{id}/rotate", "POST auth/register"} {
		bind(strings.Replace(p, " ", " /api/v1/", 1), func(w http.ResponseWriter, r *http.Request, u User) error {
			r.SetPathValue("type", resource(r))
			return g.credentials(w, r, u)
		})
	}
	m.HandleFunc("POST /api/v1/auth/{op}", func(w http.ResponseWriter, r *http.Request) {
		if e := g.auth(w, r); e != nil {
			fail(w, e)
		}
	})
	for _, p := range []string{"health/upstreams", "analytics/{view}", "request-logs", "audit-logs", "events"} {
		bind("GET /api/v1/"+p, g.observe)
	}
	bind("GET /api/v1/openapi.yaml", func(w http.ResponseWriter, r *http.Request, u User) error {
		http.ServeFile(w, r, "api/openapi.yaml")
		return nil
	})
	bind("GET /api/v1/docs/", func(w http.ResponseWriter, r *http.Request, u User) error {
		http.StripPrefix("/api/v1", http.FileServer(http.Dir("frontend/dist"))).ServeHTTP(w, r)
		return nil
	})
	static := http.FileServer(http.Dir("frontend/dist"))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; img-src 'self' data:; form-action 'self'")
		if r.Method != "GET" && r.Method != "HEAD" && (r.Header.Get("X-Nexusflow") != "1" || r.Header.Get("Sec-Fetch-Site") == "cross-site") {
			fail(w, forbidden)
			return
		}
		if r.Method == "HEAD" {
			r.Method = "GET"
		}
		if r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/assets/") && safeURL(r) {
			static.ServeHTTP(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if r.URL.Path != "/api/v1/events" {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			defer cancel()
			r = r.WithContext(ctx)
		}
		if _, pattern := m.Handler(r); pattern == "" {
			for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
				q := r.Clone(r.Context())
				q.Method = method
				if _, pattern = m.Handler(q); pattern != "" {
					fail(w, statusError{405, "method not allowed"})
					return
				}
			}
			fail(w, missing)
			return
		}
		m.ServeHTTP(w, r)
	})
}
