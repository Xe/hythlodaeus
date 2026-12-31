package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestMissingRouteErrorPage(t *testing.T) {
	t.Parallel()
	s := New()
	for _, tt := range []struct {
		name, method, accept string
		html                 bool
	}{
		{"browser", "GET", "text/html,application/xhtml+xml,*/*;q=0.8", true},
		{"head", "HEAD", "text/html", true},
		{"default", "GET", "", false},
		{"curl", "GET", "*/*", false},
		{"api", "GET", "application/json", false},
		{"excluded", "GET", "text/html;q=0,*/*", false},
		{"prefer plain", "GET", "text/plain, text/html;q=0.5", false},
		{"text wildcard only", "GET", "text/*", false},
		{"prefer text wildcard", "GET", "text/html;q=0.2, text/*;q=0.9", false},
		{"prefer global wildcard", "GET", "*/*;q=0.9, text/html;q=0.2", false},
		{"text overrides global", "GET", "text/html;q=0.5, text/*;q=0.1, */*", true},
		{"plain exclusion overrides wildcards", "GET", "*/*, text/*, text/plain;q=0, text/html;q=0.2", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, "https://missing.test/private?token=secret", nil)
			r.Header.Set("Accept", tt.accept)
			r.Header.Set("X-Request-Id", "forged")
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if w.Code != 404 || w.Header().Get("Vary") != "Accept" {
				t.Fatalf("status %d, headers %v", w.Code, w.Header())
			}
			body := w.Body.String()
			if !tt.html {
				if body != "upstream server not found\n" {
					t.Error("expected original plain text error")
				}
				return
			}
			if w.Header().Get("Content-Type") != "text/html; charset=utf-8" || w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("headers %v", w.Header())
			}
			if tt.method == "HEAD" {
				if body != "" {
					t.Error("HEAD returned a body")
				}
				return
			}
			for _, want := range []string{"HTTP 404", "<h1>Not Found</h1>", "data:font/woff2;base64,", "<code>" + r.Header.Get("X-Request-Id") + "</code>"} {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q", want)
				}
			}
			for _, unwanted := range []string{"forged", "private?", "token=secret", "ZgotmplZ"} {
				if strings.Contains(body, unwanted) {
					t.Errorf("unexpected %q", unwanted)
				}
			}
		})
	}
}

func TestProxyErrorPage(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		err    error
		status int
	}{
		{"upload", &http.MaxBytesError{}, 413},
		{"backend", errors.New("private backend"), 502},
		{"timeout", os.ErrDeadlineExceeded, 504},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("Accept", "text/html")
			w := httptest.NewRecorder()
			proxyError(w, r, tt.err)
			body := w.Body.String()
			if w.Code != tt.status || !strings.Contains(body, "<h1>"+http.StatusText(tt.status)+"</h1>") || strings.Contains(body, "private backend") {
				t.Errorf("unexpected proxy error page for status %d", w.Code)
			}
		})
	}
}

func TestApplicationErrorPassesThrough(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(503)
		w.Write([]byte(`{"error":"maintenance"}`))
	}))
	defer upstream.Close()
	r := httptest.NewRequest("GET", "https://app.test/", nil)
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	accessTestServer(t, upstream.URL).ServeHTTP(w, r)
	if w.Code != 503 || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != `{"error":"maintenance"}` {
		t.Error("controller replaced application response")
	}
}
