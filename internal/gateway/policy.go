package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/redis/go-redis/v9"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var charge = redis.NewScript(`
local t=redis.call('TIME')
local now=t[1]*1000+math.floor(t[2]/1000)
local key=KEYS[1]
local cap=tonumber(ARGV[2])
local ms=tonumber(ARGV[3])*1000
if ARGV[1]=='fixed' then
 local ttl=ms-now%ms
 local count=redis.call('INCR',key..':'..math.floor(now/ms))
 if count==1 then redis.call('PEXPIRE',key..':'..math.floor(now/ms),ttl) end
 if count>cap then return ttl end
elseif ARGV[1]=='sliding' then
 redis.call('ZREMRANGEBYSCORE',key,0,now-ms)
 if redis.call('ZCARD',key)>=cap then return redis.call('ZRANGE',key,0,0,'WITHSCORES')[2]+ms-now end
 redis.call('ZADD',key,now,ARGV[5])
 redis.call('PEXPIRE',key,ms)
else
 local burst=tonumber(ARGV[4])
 if burst==0 then burst=cap end
 local v=redis.call('HMGET',key,'tokens','last')
 local left=math.min(burst,(tonumber(v[1]) or burst)+math.max(0,now-(tonumber(v[2]) or now))*cap/ms)
 if left<1 then return math.ceil((1-left)*ms/cap) end
 redis.call('HSET',key,'tokens',left-1,'last',now)
 redis.call('PEXPIRE',key,math.ceil(ms*burst/cap)+1000)
end
return 0
`)

func subject(l Limit, route, addr, key, user string) string {
	switch l.Scope {
	case "global":
		return "*"
	case "route":
		return route
	case "ip":
		return addr
	case "key":
		return key
	case "user":
		return user
	}
	return ""
}
func (g *Gateway) limit(w http.ResponseWriter, r *http.Request, s *snapshot, a *Route, key, user string) error {
	for _, l := range s.Limits {
		if l.Route != "" && l.Route != a.ID {
			continue
		}
		v := subject(l, a.ID, ip(r), key, user)
		if v == "" {
			return forbidden
		}
		id := fmt.Sprintf("quota:%x", digest(fmt.Sprint(l, "/", v)))
		ms, e := charge.Run(r.Context(), g.quota, []string{id}, l.Kind, l.Count, l.Window, l.Burst, token()).Int64()
		if e != nil {
			depErrors.WithLabelValues("quota").Inc()
			return unavailable
		}
		if ms > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt((ms+999)/1000, 10))
			rejected.Inc()
			return statusError{429, "quota exceeded"}
		}
	}
	return nil
}

type cached struct {
	Header http.Header
	Body   []byte
	At     int64
}

func (g *Gateway) invalidate(ctx context.Context, service string) error {
	return g.quota.Set(ctx, "gen:"+service, token(), 0).Err()
}
func cacheable(r *http.Request) bool {
	if r.Method != "GET" || r.ContentLength != 0 {
		return false
	}
	for _, k := range []string{"Authorization", "Cookie", "X-Api-Key", "Range", "Cache-Control", "Pragma", "If-None-Match", "If-Modified-Since", "If-Range", "If-Match", "If-Unmodified-Since", "Upgrade"} {
		if _, ok := r.Header[k]; ok {
			return false
		}
	}
	return true
}
func freshness(res *http.Response, ttl int, now time.Time) int {
	h := res.Header
	if res.StatusCode != 200 || res.ContentLength < 0 || res.ContentLength > 256*1024 || len(h.Values("Set-Cookie")) != 0 || h.Get("Content-Range") != "" || strings.Contains(h.Get("Content-Type"), "event-stream") {
		return 0
	}
	for _, v := range strings.Split(strings.ToLower(strings.Join(h.Values("Vary"), ",")), ",") {
		switch strings.TrimSpace(v) {
		case "", "accept", "accept-encoding", "accept-language":
		default:
			return 0
		}
	}
	public, age := false, -1
	for _, d := range strings.Split(strings.ToLower(strings.Join(h.Values("Cache-Control"), ",")), ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(d), "=")
		switch k {
		case "public":
			public = true
		case "max-age", "s-maxage":
			n, e := strconv.Atoi(v)
			if e != nil || n < 0 {
				return 0
			}
			if age < 0 || age > n {
				age = n
			}
		case "must-revalidate", "proxy-revalidate", "immutable":
		default:
			return 0
		}
	}
	if !public || age <= 0 {
		return 0
	}
	used := 0
	if h.Get("Age") != "" {
		v, e := strconv.Atoi(h.Get("Age"))
		if e != nil || v < 0 {
			return 0
		}
		used = v
	}
	if d, e := http.ParseTime(h.Get("Date")); e == nil {
		used = max(used, int(now.Sub(d).Seconds()))
	}
	return max(0, min(ttl, age-used))
}
func (g *Gateway) lookup(w http.ResponseWriter, r *http.Request, s *snapshot, a *Route, rec *record) (bool, string) {
	if _, ok := s.cache[a.ID]; !ok || !cacheable(r) {
		return false, ""
	}
	gen, e := g.quota.Get(r.Context(), "gen:"+a.Service).Result()
	if e == redis.Nil {
		if g.quota.SetNX(r.Context(), "gen:"+a.Service, token(), 0).Err() != nil {
			return false, ""
		}
		gen, e = g.quota.Get(r.Context(), "gen:"+a.Service).Result()
	}
	if e != nil {
		return false, ""
	}
	parts := []any{gen, s.rev, a.ID, r.Host, r.URL.RequestURI(), r.Header.Values("Accept"), r.Header.Values("Accept-Encoding"), r.Header.Values("Accept-Language")}
	b, _ := json.Marshal(parts)
	k := fmt.Sprintf("cache:%x", digest(string(b)))
	data, e := g.cache.Get(r.Context(), k).Bytes()
	if e != nil && e != redis.Nil {
		depErrors.WithLabelValues("cache").Inc()
		return false, ""
	}
	var v cached
	if e == nil && json.Unmarshal(data, &v) == nil {
		for name, vals := range v.Header {
			w.Header()[name] = vals
		}
		age, _ := strconv.Atoi(v.Header.Get("Age"))
		w.Header().Set("Age", strconv.Itoa(age+int(time.Now().Unix()-v.At)))
		w.Header().Set("X-Nexusflow-Cache", "hit")
		rec.Cache = "hit"
		hits.Inc()
		w.Write(v.Body)
		return true, ""
	}
	misses.Inc()
	rec.Cache = "miss"
	w.Header().Set("X-Nexusflow-Cache", "miss")
	return false, k
}
func (g *Gateway) fill(ctx context.Context, k string, res *http.Response, c Cache) error {
	ttl := freshness(res, c.TTL, time.Now())
	if ttl <= 0 {
		return nil
	}
	select {
	case g.fills <- true:
		defer func() { <-g.fills }()
	default:
		return nil
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 256*1024+1))
	res.Body.Close()
	if e != nil || int64(len(b)) != res.ContentLength {
		return io.ErrUnexpectedEOF
	}
	res.Body = io.NopCloser(bytes.NewReader(b))
	v, _ := json.Marshal(cached{res.Header.Clone(), b, time.Now().Unix()})
	if g.cache.Set(ctx, k, v, time.Duration(ttl)*time.Second).Err() != nil {
		depErrors.WithLabelValues("cache").Inc()
	}
	return nil
}
