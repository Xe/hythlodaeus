package server

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"github.com/google/uuid"
	"golang.org/x/net/websocket"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type logBuffer struct {
	sync.Mutex
	bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.Write(p)
}
func captureAccessLog(t *testing.T) *logBuffer {
	t.Helper()
	b := new(logBuffer)
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(b, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return b
}
func (b *logBuffer) entries(t *testing.T) []map[string]any {
	t.Helper()
	b.Lock()
	defer b.Unlock()
	var entries []map[string]any
	if b.Len() == 0 {
		return entries
	}
	for _, line := range bytes.Split(bytes.TrimSpace(b.Bytes()), []byte("\n")) {
		var entry map[string]any
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if entry["msg"] == "request" {
			entries = append(entries, entry)
		}
	}
	return entries
}

func TestAccessLogCompletedRequest(t *testing.T) {
	logs := captureAccessLog(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, "created")
	}))
	defer backend.Close()
	target, _ := url.Parse(backend.URL)
	s := New()
	s.routingTable.Store(&RoutingTable{backendsByHost: map[string][]routingTableBackend{"app.test": {{path: "/", pathType: "Prefix", url: target, proxy: newBackendProxy(target, nil)}}}})
	r := httptest.NewRequest("POST", "http://app.test/item?q=1", strings.NewReader("payload"))
	r.RequestURI = "/item?q=1"
	r.RemoteAddr = "192.0.2.10:12345"
	r.Header.Set("Referer", "https://example.test/start")
	r.Header.Set("User-Agent", "test-agent")
	r.Header.Set("X-Tls-Fingerprint-Ja4", "forged")
	r.SetBasicAuth("alice", "secret-password")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	entries := logs.entries(t)
	if len(entries) != 1 {
		t.Fatalf("access records = %d, want 1", len(entries))
	}
	e := entries[0]
	for key, want := range map[string]any{
		"remote_addr": "192.0.2.10", "remote_user": "alice", "request": "POST /item?q=1 HTTP/1.1",
		"status": float64(201), "body_bytes_sent": float64(7), "http_referer": "https://example.test/start",
		"http_user_agent": "test-agent", "host": "app.test", "ja4": "", "upstream_status": float64(201),
		"upstream_addr": target.Host, "upstream_response_length": float64(7), "request_body_bytes": float64(7),
	} {
		if e[key] != want {
			t.Errorf("%s = %#v, want %#v", key, e[key], want)
		}
	}
	for _, key := range []string{"time_local", "request_length", "request_time", "proxy_upstream_name", "proxy_alternative_upstream_name", "upstream_response_time", "req_id"} {
		if _, ok := e[key]; !ok {
			t.Errorf("missing %s", key)
		}
	}
	id, err := uuid.Parse(e["req_id"].(string))
	if err != nil || id.Version() != 7 {
		t.Fatalf("request ID must be UUIDv7: %v, %v", id, err)
	}
	if e["req_id"] != r.Header.Get("X-Request-Id") {
		t.Error("request ID differs from forwarded header")
	}
	if strings.Contains(logs.String(), "secret-password") || strings.Contains(logs.String(), "forged") {
		t.Fatal("logged credential or forged fingerprint")
	}
}

func TestAccessLogLocalResponses(t *testing.T) {
	logs := captureAccessLog(t)
	s := New()
	s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://missing.test/", nil))
	entries := logs.entries(t)
	if len(entries) != 1 {
		t.Fatalf("access records = %d", len(entries))
	}
	if entries[0]["status"] != float64(404) {
		t.Fatalf("unexpected record: %v", entries[0])
	}
	if entries[0]["upstream_status"] != nil {
		t.Fatal("404 must not invent an upstream response")
	}
}

func accessTestServer(t *testing.T, target string) *Server {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	s := New()
	s.routingTable.Store(&RoutingTable{backendsByHost: map[string][]routingTableBackend{"app.test": {{path: "/", pathType: "Prefix", url: u, upstreamName: "default-app-http", proxy: newBackendProxy(u, nil)}}}})
	return s
}

func TestAccessLogPolicies(t *testing.T) {
	for _, tc := range []struct {
		name   string
		policy routePolicy
		status int
	}{
		{"redirect", routePolicy{redirect: true}, 308},
		{"auth unavailable", routePolicy{realm: "test"}, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureAccessLog(t)
			s := accessTestServer(t, "http://unused.test")
			s.routingTable.Load().(*RoutingTable).backendsByHost["app.test"][0].policy = tc.policy
			s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://app.test/", nil))
			entries := logs.entries(t)
			if len(entries) != 1 || entries[0]["status"] != float64(tc.status) {
				t.Fatalf("unexpected logs: %v", entries)
			}
			if entries[0]["upstream_status"] != nil || entries[0]["upstream_response_time"] != nil {
				t.Fatal("local response reported an upstream request")
			}
		})
	}
}

func waitAccessRecords(t *testing.T, logs *logBuffer, count int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		entries := logs.entries(t)
		if len(entries) >= count {
			return entries
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %d access records, want %d", len(entries), count)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAccessLogTLSFingerprint(t *testing.T) {
	logs := captureAccessLog(t)
	fingerprints := make(chan string, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fingerprints <- r.Header.Get("X-Tls-Fingerprint-Ja4")
		io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	s := accessTestServer(t, upstream.URL)
	ingress := httptest.NewUnstartedServer(s.ja4m.Wrap(s))
	ingress.EnableHTTP2 = true
	ingress.Config.ConnState = s.ja4m.ConnStateCallback
	ingress.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		s.ja4m.StoreFingerprintFromClientHello(hello)
		return nil, nil
	}}
	ingress.StartTLS()
	defer ingress.Close()
	for range 2 {
		req, _ := http.NewRequest("GET", ingress.URL+"/", nil)
		req.Host = "app.test"
		req.Header.Set("X-Tls-Fingerprint-Ja4", "forged")
		resp, err := ingress.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.ProtoMajor != 2 {
			t.Fatalf("expected HTTP/2, got %s", resp.Proto)
		}
	}
	entries := waitAccessRecords(t, logs, 2)
	for _, e := range entries {
		fingerprint := <-fingerprints
		if fingerprint == "" || fingerprint == "forged" || e["ja4"] != fingerprint {
			t.Fatalf("incorrect JA4: log=%v upstream=%s", e["ja4"], fingerprint)
		}
		id, err := uuid.Parse(e["req_id"].(string))
		if err != nil || id.Version() != 7 {
			t.Fatalf("invalid UUIDv7: %v %v", id, err)
		}
	}
	if entries[0]["req_id"] == entries[1]["req_id"] {
		t.Fatal("reused request ID")
	}
}

func TestAccessLogWebSocket(t *testing.T) {
	logs := captureAccessLog(t)
	upstream := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) { io.Copy(ws, ws) }))
	defer upstream.Close()
	s := accessTestServer(t, upstream.URL)
	ingress := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.Host = "app.test"; s.ServeHTTP(w, r) }))
	defer ingress.Close()
	ws, err := websocket.Dial(strings.Replace(ingress.URL, "http:", "ws:", 1), "", ingress.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetDeadline(time.Now().Add(3 * time.Second))
	io.WriteString(ws, "hello")
	buf := make([]byte, 5)
	if _, err := io.ReadFull(ws, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
	ws.Close()
	e := waitAccessRecords(t, logs, 1)[0]
	if e["status"] != float64(101) || e["upstream_status"] != float64(101) {
		t.Fatalf("incorrect upgrade status: %v", e)
	}
}

func TestAccessLogStreaming(t *testing.T) {
	logs := captureAccessLog(t)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(103)
		io.WriteString(w, "first\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, "second\n")
	}))
	defer upstream.Close()
	s := accessTestServer(t, upstream.URL)
	ingress := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.Host = "app.test"; s.ServeHTTP(w, r) }))
	defer ingress.Close()
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(ingress.URL)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make([]byte, 6)
	if _, err := io.ReadFull(resp.Body, first); err != nil || string(first) != "first\n" {
		close(release)
		t.Fatalf("first chunk = %q, %v", first, err)
	}
	if len(logs.entries(t)) != 0 {
		close(release)
		t.Fatal("logged before response completed")
	}
	close(release)
	rest, err := io.ReadAll(resp.Body)
	if err != nil || string(rest) != "second\n" {
		t.Fatalf("rest = %q, %v", rest, err)
	}
	e := waitAccessRecords(t, logs, 1)[0]
	if e["status"] != float64(200) || e["body_bytes_sent"] != float64(13) || e["upstream_response_length"] != float64(13) {
		t.Fatalf("incorrect stream metrics: %v", e)
	}
}

func TestAccessLogRejectedUpgrade(t *testing.T) {
	logs := captureAccessLog(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", "unexpected-protocol")
		w.WriteHeader(101)
	}))
	defer upstream.Close()
	s := accessTestServer(t, upstream.URL)
	req := httptest.NewRequest("GET", "http://app.test/", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != 502 {
		t.Fatalf("expected rejected upgrade, got %d", w.Code)
	}
	e := logs.entries(t)[0]
	if e["status"] != float64(502) || e["upstream_status"] != float64(101) {
		t.Fatalf("incorrect rejected upgrade status: %v", e)
	}
}

func TestAccessLogAbortedResponse(t *testing.T) {
	logs := captureAccessLog(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		io.WriteString(w, "short")
	}))
	defer upstream.Close()
	s := accessTestServer(t, upstream.URL)
	ingress := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.Host = "app.test"; s.ServeHTTP(w, r) }))
	defer ingress.Close()
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(ingress.URL)
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	e := waitAccessRecords(t, logs, 1)[0]
	if e["request_complete"] != false || e["status"] != float64(200) || e["upstream_response_length"] != float64(5) {
		t.Fatalf("incorrect aborted response: %v", e)
	}
}
