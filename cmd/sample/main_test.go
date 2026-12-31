package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSample(t *testing.T) {
	s := sample("demo1")
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"GET", "/health", 204, ""},
		{"POST", "/mode", 400, ""},
		{"GET", "/mode", 404, ""},
		{"GET", "/demo?x=hidden", 400, ""},
		{"GET", "/demo", 200, `{"id":"demo1","counter":1}`},
		{"GET", "/hello", 200, `{"id":"demo1","counter":2}`},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Header.Set("X-Test", "private")
		r.Header.Set("Cookie", "private")
		s.ServeHTTP(w, r)
		if w.Code != tc.status || strings.TrimSpace(w.Body.String()) != tc.body {
			t.Errorf("unexpected %s %s response: %d %q", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}
