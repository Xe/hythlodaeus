package server

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Xe/hythlodaeus/watcher"
	"golang.org/x/net/websocket"
	networking "k8s.io/api/networking/v1"
)

func testBackendProxy(t *testing.T, backend string, annotations map[string]string) *backendProxy {
	t.Helper()
	target, err := url.Parse(backend)
	if err != nil {
		t.Fatal(err)
	}
	proxy := newBackendProxy(target, annotations)
	if tr := proxy.dedicatedTransport; tr != nil {
		t.Cleanup(tr.CloseIdleConnections)
	}
	return proxy
}

func TestGRPCUpstream(t *testing.T) {
	t.Parallel()
	// A gRPC unary request carrying a three-byte protobuf message.
	frame := []byte{0, 0, 0, 0, 3, 0x0a, 1, 'a'}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.TLS != nil || r.URL.Path != "/example.Echo/Call" || r.Header.Get("Te") != "trailers" {
			t.Errorf("unexpected upstream request: %s %s TLS=%t headers=%v", r.Proto, r.URL.Path, r.TLS != nil, r.Header)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, frame) {
			t.Errorf("upstream frame = %x, err = %v", body, err)
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		w.Write(frame)
		w.Header().Set("Grpc-Status", "0")
	}))
	upstream.Config.Protocols = new(http.Protocols)
	upstream.Config.Protocols.SetUnencryptedHTTP2(true)
	upstream.Start()
	defer upstream.Close()
	rule := &networking.Ingress{}
	rule.Namespace = "example"
	rule.Annotations = map[string]string{"nginx.ingress.kubernetes.io/backend-protocol": "GRPC"}
	root := networking.PathTypePrefix
	rule.Spec.Rules = []networking.IngressRule{{
		Host: "rpc.example.test",
		IngressRuleValue: networking.IngressRuleValue{HTTP: &networking.HTTPIngressRuleValue{Paths: []networking.HTTPIngressPath{{
			Path: "/", PathType: &root,
			Backend: networking.IngressBackend{Service: &networking.IngressServiceBackend{Name: "echo", Port: networking.ServiceBackendPort{Number: 50051}}},
		}}}},
	}}
	srv := New()
	srv.Update(&watcher.Payload{Ingresses: []watcher.IngressPayload{{Ingress: rule}}})
	route, err := srv.routingTable.Load().(*RoutingTable).getRoute("rpc.example.test", "/example.Echo/Call")
	if err != nil {
		t.Fatal(err)
	}
	// Resolve the Kubernetes Service to the loopback test server.
	transport := route.proxy.handler.Transport.(*http.Transport).Clone()
	route.proxy.handler.Transport = transport
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "echo.example.svc.cluster.local:50051" {
			t.Errorf("unexpected backend %q", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
	}
	t.Cleanup(transport.CloseIdleConnections)
	ingress := httptest.NewUnstartedServer(srv)
	ingress.EnableHTTP2 = true
	ingress.StartTLS()
	defer ingress.Close()
	req, err := http.NewRequest(http.MethodPost, ingress.URL+"/example.Echo/Call", bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "rpc.example.test"
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("Te", "trailers")
	resp, err := ingress.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.ProtoMajor != 2 || !bytes.Equal(body, frame) || resp.Trailer.Get("Grpc-Status") != "0" {
		t.Fatalf("response = %s %x trailers=%v err=%v", resp.Proto, body, resp.Trailer, err)
	}
}

func TestProxyBodyLimit(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		content    string
		chunked    bool
		wantStatus int
	}{
		{"at limit", "hello", false, 200},
		{"known length over limit", "hello!", false, 413},
		{"chunked at limit", "hello", true, 200},
		{"chunked over limit", "hello!", true, 413},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err == nil {
					w.Write(body)
				}
			}))
			defer upstream.Close()
			ingress := httptest.NewServer(testBackendProxy(t, upstream.URL, map[string]string{"nginx.ingress.kubernetes.io/proxy-body-size": "5"}))
			defer ingress.Close()
			req, err := http.NewRequest(http.MethodPost, ingress.URL, strings.NewReader(tt.content))
			if err != nil {
				t.Fatal(err)
			}
			if tt.chunked {
				req.ContentLength = -1
			}
			resp, err := ingress.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != tt.wantStatus || (tt.wantStatus == 200 && string(body) != tt.content) {
				t.Fatalf("got %d body %q err %v, want %d", resp.StatusCode, body, err, tt.wantStatus)
			}
		})
	}
}

func TestProxyWebSocket(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		io.Copy(ws, ws)
	}))
	defer upstream.Close()
	ingress := httptest.NewServer(testBackendProxy(t, upstream.URL, map[string]string{
		"nginx.ingress.kubernetes.io/proxy-read-timeout": "900",
		"nginx.ingress.kubernetes.io/proxy-send-timeout": "900",
	}))
	defer ingress.Close()
	ws, err := websocket.Dial(strings.Replace(ingress.URL, "http:", "ws:", 1), "", ingress.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetDeadline(time.Now().Add(5 * time.Second))
	for _, msg := range []string{"hello", "again"} {
		if _, err := io.WriteString(ws, msg); err != nil {
			t.Fatal(err)
		}
		data := make([]byte, len(msg))
		if _, err := io.ReadFull(ws, data); err != nil || string(data) != msg {
			t.Fatalf("echo = %q, err=%v", data, err)
		}
	}
}

func TestUpstreamIdleDeadlines(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		operation func(*upstreamConn) error
	}{
		{"read", func(c *upstreamConn) error { _, err := c.Read(make([]byte, 1)); return err }},
		{"send", func(c *upstreamConn) error { _, err := c.Write([]byte{1}); return err }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			c := &upstreamConn{Conn: a, readTimeout: 10 * time.Millisecond, sendTimeout: 10 * time.Millisecond}
			c.readingResponse.Store(true)
			err := tt.operation(c)
			if e, ok := err.(net.Error); !ok || !e.Timeout() {
				t.Fatalf("expected a timeout, got %v", err)
			}
		})
	}
}

func TestProxyLargeHeaders(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Large", strings.Repeat("x", 128<<10))
		io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	for _, tt := range []struct {
		name, size string
		want       int
	}{
		{"fits", "256k", 200},
		{"too large", "16k", 502},
	} {
		t.Run(tt.name, func(t *testing.T) {
			proxy := testBackendProxy(t, upstream.URL, map[string]string{"nginx.ingress.kubernetes.io/proxy-buffer-size": tt.size})
			w := httptest.NewRecorder()
			proxy.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://ingress.test", nil))
			if w.Code != tt.want {
				t.Fatalf("status = %d, want %d", w.Code, tt.want)
			}
		})
	}
}

func TestProxyReadTimeout(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name            string
		stalledResponse bool
		want            int
	}{
		{"response stalls", true, 504},
		{"upload exceeds read timeout", false, 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			started := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				if tt.stalledResponse {
					<-r.Context().Done()
					return
				}
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					return
				}
				io.WriteString(w, "ok")
			}))
			defer upstream.Close()
			ingress := httptest.NewServer(testBackendProxy(t, upstream.URL, map[string]string{"nginx.ingress.kubernetes.io/proxy-read-timeout": "1"}))
			defer ingress.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var body io.Reader
			if !tt.stalledResponse {
				read, write := io.Pipe()
				defer write.Close()
				body = read
				go func() {
					write.Write([]byte("first"))
					select {
					case <-started:
					case <-ctx.Done():
						return
					}
					select {
					case <-time.After(1200 * time.Millisecond):
					case <-ctx.Done():
						return
					}
					write.Write([]byte("second"))
					write.Close()
				}()
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, ingress.URL, body)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := ingress.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.want)
			}
		})
	}
}
