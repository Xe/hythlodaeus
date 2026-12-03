package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Xe/hythlodaeus/watcher"
	networking "k8s.io/api/networking/v1"
)

func TestManagementLifecycle(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := New(WithHTTPBind("127.0.0.1:0"), WithHTTPSBind("127.0.0.1:0"), WithProxyProtocol(true))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("server did not shut down")
		}
	})
	client := http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	get := func(path string) (int, string) {
		t.Helper()
		r, err := client.Get("http://" + ln.Addr().String() + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		return r.StatusCode, string(b)
	}
	if code, _ := get("/healthz"); code != 200 {
		t.Fatalf("health = %d", code)
	}
	if code, _ := get("/readyz"); code != 503 {
		t.Fatalf("ready before update = %d", code)
	}
	s.Update(&watcher.Payload{Ingresses: []watcher.IngressPayload{ingressRoute("web", "web.test", "/", networking.PathTypePrefix)}})
	end := time.Now().Add(3 * time.Second)
	for {
		code, _ := get("/readyz")
		if code == 200 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("ready after update = %d", code)
		}
		time.Sleep(10 * time.Millisecond)
	}
	rw := httptest.NewRecorder()
	s.ServeHTTP(rw, httptest.NewRequest("GET", "http://unused.test/metrics", nil))
	if rw.Code != 404 {
		t.Fatalf("public listener metrics = %d", rw.Code)
	}
	code, body := get("/metrics")
	if code != 200 {
		t.Fatal(code)
	}
	for _, metric := range []string{"hythlodaeus_ingress_requests_total 1\n", "hythlodaeus_routing_updates_total 1\n", "hythlodaeus_routes 1\n"} {
		if !strings.Contains(body, metric) {
			t.Errorf("missing metric %q in %q", metric, body)
		}
	}
}

func TestIngressBindFailureStopsManagement(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	s := New(WithHTTPBind("127.0.0.1:0"), WithHTTPSBind(busy.Addr().String()), WithManagementBind("127.0.0.1:0"))
	s.Update(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := s.Run(ctx); err == nil || !strings.Contains(err.Error(), "listen for HTTPS") || ctx.Err() != nil {
		t.Fatalf("expected prompt ingress bind error, got %v (context %v)", err, ctx.Err())
	}
}
