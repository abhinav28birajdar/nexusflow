package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestPreviewIsolation(t *testing.T) {
	calls := 0
	c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "http://127.0.0.1:18080/preview" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Api-Key") != "" {
			t.Fatal("client input reached backend")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Set-Cookie": {"bad=1"}}, Body: io.NopCloser(strings.NewReader(`{"id":"demo1","counter":33,"private":"redacted"}`))}, nil
	})}
	h := preview(c)
	for _, p := range []string{"/metrics", "/ready", "/api/v1/config", "/admin", "/docs/", "/mode", "/demo?x=1", "//demo", "/../demo", "/health"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		if w.Code < 400 {
			t.Fatal(p)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/demo", nil))
	if w.Code < 400 || calls != 0 {
		t.Fatal("unexpected proxy request")
	}
	w = httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/demo", nil)
	for _, k := range []string{"Authorization", "Cookie", "X-Api-Key"} {
		r.Header.Set(k, "client-value")
	}
	h.ServeHTTP(w, r)
	if w.Code != 200 || calls != 1 || strings.TrimSpace(w.Body.String()) != `{"id":"demo1","counter":33}` || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("unexpected response")
	}
}
