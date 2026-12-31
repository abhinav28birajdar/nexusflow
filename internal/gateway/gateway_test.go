package gateway

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"github.com/golang-jwt/jwt/v5"
	"go.uber.org/goleak"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }
func fixture(t testing.TB) *snapshot {
	t.Helper()
	s, e := new(Gateway).compile(Config{Services: []Service{{ID: "api"}}, Routes: []Route{
		{ID: "root", Service: "api", Methods: []string{"GET"}, Path: "/v", Public: true},
		{ID: "nested", Service: "api", Methods: []string{"GET"}, Path: "/v/test", Scope: "read"},
		{ID: "detail", Service: "api", Methods: []string{"GET"}, Path: "/v/test", Exact: true, Version: "2", Host: "example.com", Headers: map[string]string{"X-Region": "west"}, Scope: "read"},
	}}, 1)
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func TestMatch(t *testing.T) {
	s := fixture(t)
	for _, tc := range []struct{ path, method, want, allow string }{{"/v/test", "GET", "detail", ""}, {"/v/test/", "GET", "nested", ""}, {"/v/test/a%20b?q=x&q=y", "GET", "nested", ""}, {"/v", "POST", "", "GET"}, {"/very", "GET", "", ""}} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Header.Set("X-Api-Version", "2")
		r.Header.Set("X-Region", "west")
		a, allow := s.match(r)
		id := ""
		if a != nil {
			id = a.ID
		}
		if id != tc.want || allow != tc.allow {
			t.Fatalf("%v: got %s %s", tc, id, allow)
		}
	}
	c := s.Config
	c.Routes = append(c.Routes, Route{ID: "dup", Service: "api", Path: "/v", Public: true, Methods: []string{"GET"}})
	if _, e := new(Gateway).compile(c, 1); e == nil {
		t.Fatal("conflict accepted")
	}
	for _, p := range []string{"/a//b", "/a/%2f", "/%2e%2e/s", "/v/%252f", "/a?b;c"} {
		if safeURL(httptest.NewRequest("GET", p, nil)) {
			t.Error(p)
		}
	}
}
func TestNetworkBoundary(t *testing.T) {
	g := &Gateway{rules: rules("https://up:443=10.2.0.0/16,https://up:443=fd01::/16")}
	u, _ := url.Parse("https://up:443")
	if !g.allowed(u) {
		t.Fatal("approved host denied")
	}
	for _, a := range []string{"127.0.0.1", "::1", "169.254.169.254", "::ffff:169.254.169.254", "fe80::1", "10.1.1.1", "100.100.100.200"} {
		if g.permitted(u, netip.MustParseAddr(a)) {
			t.Error(a)
		}
	}
	for _, a := range []string{"10.2.3.4", "fd01::2"} {
		if !g.permitted(u, netip.MustParseAddr(a)) {
			t.Error(a)
		}
	}
	for _, s := range []string{"file://up:443", "https://a@up:443", "https://up:80", "https://up:443/admin", "https://up:443?x=2"} {
		v, _ := url.Parse(s)
		if g.allowed(v) {
			t.Error(s)
		}
	}
}
func TestJSON(t *testing.T) {
	r := httptest.NewRequest("POST", "/v/a?q=a&q=b", strings.NewReader("{\"n\":123456789012345678}"))
	r.Header.Set("Content-Type", "application/json")
	if e := transform(r, &Route{Path: "/v", Rewrite: "/api", Fields: map[string]string{"name": "safe"}}); e != nil {
		t.Fatal(e)
	}
	b, _ := io.ReadAll(r.Body)
	if r.URL.RequestURI() != "/api/a?q=a&q=b" || string(b) != "{\"n\":123456789012345678,\"name\":\"safe\"}" || r.ContentLength != int64(len(b)) {
		t.Fatal("invalid transformation")
	}
}
func TestBreaker(t *testing.T) {
	now := time.Unix(100, 0)
	n := &node{breaker: Breaker{Failures: 2, Seconds: 4, Recovery: 2}}
	n.result(now, false, false)
	if n.stateNow() != 0 {
		t.Fatal()
	}
	n.result(now, false, false)
	if n.stateNow() != 1 || n.until != now.Add(4*time.Second) {
		t.Fatal()
	}
	n.state = 2
	n.result(now, true, true)
	if n.stateNow() != 2 {
		t.Fatal()
	}
	n.result(now, true, true)
	if n.stateNow() != 0 {
		t.Fatal()
	}
}
func TestCacheDecision(t *testing.T) {
	now := time.Unix(100, 0)
	h := http.Header{"Cache-Control": {"public, max-age=30"}, "Date": {now.Add(-10 * time.Second).UTC().Format(http.TimeFormat)}}
	res := &http.Response{StatusCode: 200, Header: h}
	if freshness(res, 60, now) != 20 {
		t.Fatal("wrong remaining freshness")
	}
	for _, k := range []string{"private", "no-store", "no-cache", "max-age=0"} {
		h.Add("Cache-Control", k)
		if freshness(res, 60, now) != 0 {
			t.Error(k)
		}
		h.Set("Cache-Control", "public, max-age=30")
	}
	for k, v := range map[string]string{"Set-Cookie": "a=b", "Vary": "*", "Content-Type": "text/event-stream"} {
		h.Set(k, v)
		if freshness(res, 60, now) != 0 {
			t.Error(k)
		}
		h.Del(k)
	}
}
func TestJWT(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	g := &Gateway{issuer: "test", audience: "api", trust: parseTrust("one:" + base64.StdEncoding.EncodeToString(pub))}
	for _, tc := range []struct {
		aud   string
		exp   int
		valid bool
	}{{"api", 60, true}, {"wrong", 60, false}, {"api", -1, false}} {
		tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{"iss": "test", "aud": tc.aud, "sub": "user", "scope": "read", "nbf": time.Now().Unix() - 2, "exp": time.Now().Unix() + int64(tc.exp)})
		tok.Header["kid"] = "one"
		s, e := tok.SignedString(priv)
		if e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Authorization", "Bearer "+s)
		_, _, e = g.authorize(r, &Route{Scope: "read"})
		if (e == nil) != tc.valid {
			t.Error(tc, e)
		}
		r.Header.Set("Authorization", "Bearer invalid")
		if _, _, e := g.authorize(r, &Route{}); e == nil {
			t.Fatal("invalid token")
		}
	}
}
func TestConcurrentSwap(t *testing.T) {
	g := &Gateway{}
	a, b := fixture(t), fixture(t)
	b.rev = 2
	g.current.Store(a)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			r := httptest.NewRequest("GET", "/v", nil)
			for range 500 {
				if i%2 == 0 {
					g.current.Store(b)
				} else {
					g.current.Store(a)
				}
				s := g.current.Load()
				v, _ := s.match(r)
				if v.ID != "root" {
					t.Error("inconsistent route")
				}
			}
		})
	}
	wg.Wait()
}
func TestScopeAndDeadline(t *testing.T) {
	for k, want := range map[string]string{"ip": "peer", "user": "caller", "key": "prefix", "route": "r", "global": "*"} {
		if subject(Limit{Scope: k}, "r", "peer", "prefix", "caller") != want {
			t.Fatal(k)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
	s := fixture(t)
	g := &Gateway{}
	g.current.Store(s)
	w := httptest.NewRecorder()
	if g.proxy(w, r, &record{}) != unavailable {
		t.Fatal("stale snapshot served")
	}
	g.checked.Store(time.Now().Unix())
	r.URL.Path = "/v/test"
	if g.proxy(w, r, &record{}) != unauthorized {
		t.Fatal("must authenticate before proxy")
	}
}
func BenchmarkMatch(b *testing.B) {
	s := fixture(b)
	r := httptest.NewRequest("GET", "/v/test", nil)
	b.ReportAllocs()
	for b.Loop() {
		s.match(r)
	}
}
func BenchmarkPolicy(b *testing.B) {
	r := httptest.NewRequest("GET", "/v", nil)
	b.ReportAllocs()
	for b.Loop() {
		cacheable(r)
		subject(Limit{Scope: "route"}, "r", "", "", "")
	}
}
