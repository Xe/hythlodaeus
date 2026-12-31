package server

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHeaderLimits(t *testing.T) {
	captureAccessLog(t)
	s := New(WithHeaderLimits(4, 6))
	for _, tt := range []struct {
		name, host string
		header     http.Header
		want       int
	}{
		{"exact limits", "ab", http.Header{"X-Long-Name": {"12", "34"}}, 404},
		{"repeat", "a", http.Header{"X-Test": {"12", "345"}}, 431},
		{"host", "abcde", nil, 431},
		{"aggregate", "ab", http.Header{"X-A": {"123"}, "X-B": {"45"}}, 431},
		{"utf8 bytes", "a", http.Header{"X-Test": {"\u00e9\u00e9a"}}, 431},
		{"before rewrite", "a", http.Header{"X-Request-Id": {"12345"}}, 431},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.Host = tt.host
			if tt.header != nil {
				r.Header = tt.header
			}
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			// A request within the limits reaches the empty routing table.
			if w.Code != tt.want {
				t.Errorf("status = %d, want %d", w.Code, tt.want)
			}
		})
	}
	w := httptest.NewRecorder()
	s.managementHandler().ServeHTTP(w, httptest.NewRequest("GET", "http://management.test/healthz", nil))
	if w.Code != http.StatusOK {
		t.Errorf("management status = %d", w.Code)
	}
}

func TestHTTP2RegularHost(t *testing.T) {
	s := New(WithHeaderLimits(4, 6))
	for _, tt := range []struct {
		name, host string
		values     []string
		wantLarge  bool
	}{
		{"fallback at limit", "ab", []string{"ab"}, false},
		{"fallback over limit", "abc", []string{"abc"}, true},
		{"repeated host", "ab", []string{"ab", "c"}, true},
		{"distinct authority", "ab", []string{"c"}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Without :authority, Go copies the first Host into r.Host and retains the field.
			r := httptest.NewRequest("GET", "/", nil)
			r.Proto, r.ProtoMajor, r.ProtoMinor = "HTTP/2.0", 2, 0
			r.Host = tt.host
			r.Header["Host"] = tt.values
			r.Header.Set("X-Test", "1234")
			if got := s.headersTooLarge(r); got != tt.wantLarge {
				t.Errorf("headersTooLarge = %t, want %t", got, tt.wantLarge)
			}
		})
	}
}

func TestIngressHeaderLimits(t *testing.T) {
	const host = "app.test"
	full := strings.Repeat("x", 16<<10)
	for _, proto := range []int{1, 2} {
		t.Run(fmt.Sprintf("HTTP%d", proto), func(t *testing.T) {
			logs := captureAccessLog(t)
			var hits atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer backend.Close()
			s := accessTestServer(t, backend.URL)
			ingress := httptest.NewUnstartedServer(s)
			if proto == 2 {
				ingress.EnableHTTP2 = true
				ingress.StartTLS()
			} else {
				ingress.Start()
			}
			defer ingress.Close()
			for _, tt := range []struct {
				fields, extra, want int
			}{
				{1, 0, 204},
				{1, 1, 431},
				{40, 0, 204},
				{40, 1, 431},
			} {
				req, err := http.NewRequest("GET", ingress.URL, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Host = host
				// Make the client-added values predictable for the 640 KiB boundary.
				req.Header.Set("User-Agent", "test")
				req.Header.Set("Accept-Encoding", "identity")
				for i := 1; i < tt.fields; i++ {
					req.Header.Set(fmt.Sprintf("X-Test-%d", i), full)
				}
				last := full
				if tt.fields == 40 {
					last = full[len(host)+len("test")+len("identity"):]
				}
				req.Header.Set("X-Test", last+strings.Repeat("x", tt.extra))
				resp, err := ingress.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.ProtoMajor != proto || resp.StatusCode != tt.want {
					t.Errorf("%+v: got %s %s", tt, resp.Proto, resp.Status)
				}
			}
			if hits.Load() != 2 || s.requests.Load() != 4 {
				t.Errorf("backend hits = %d, requests = %d", hits.Load(), s.requests.Load())
			}
			records := waitAccessRecords(t, logs, 4)
			if records[1]["status"] != float64(431) || records[3]["status"] != float64(431) {
				t.Error("missing 431 in access log")
			}
		})
	}
}

func TestIngressMaxHeaderBytes(t *testing.T) {
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			s := New(WithMaxHeaderBytes(1024))
			srv := &http.Server{Handler: s}
			client := &http.Client{}
			if scheme == "https" {
				cert := httptest.NewTLSServer(http.NotFoundHandler())
				srv.TLSConfig = cert.TLS.Clone()
				client = cert.Client()
				cert.Close()
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- s.serveIngress(ctx, srv, ln) }()
			t.Cleanup(func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			})

			// Exceed the parser limit plus net/http's read buffer allowance.
			// The value alone is still below both handler limits.
			req, err := http.NewRequest("GET", scheme+"://"+ln.Addr().String()+"/", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-Test", strings.Repeat("x", 8192))
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge || s.requests.Load() != 0 {
				t.Fatalf("status = %d, handler calls = %d", resp.StatusCode, s.requests.Load())
			}
		})
	}
}
