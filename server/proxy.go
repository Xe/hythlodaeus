package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type backendProxy struct {
	handler            *httputil.ReverseProxy
	dedicatedTransport *http.Transport
	bodyLimit          int64
	readTimeout        bool
	configErr          error
}

// nginxSize accepts byte counts and the binary unit suffixes used in Ingress annotations.
func nginxSize(value string) (int64, error) {
	multiplier := int64(1)
	if len(value) > 0 {
		switch strings.ToLower(value[len(value)-1:]) {
		case "k":
			multiplier = 1 << 10
		case "m":
			multiplier = 1 << 20
		case "g":
			multiplier = 1 << 30
		}
	}
	if multiplier != 1 {
		value = value[:len(value)-1]
	}
	n, err := strconv.ParseUint(value, 10, 63)
	if err != nil || n > uint64(math.MaxInt64/multiplier) {
		return 0, fmt.Errorf("invalid byte count %q", value)
	}
	return int64(n) * multiplier, nil
}

func proxyTimeout(annotations map[string]string, key string) (time.Duration, error) {
	value, ok := annotations["nginx.ingress.kubernetes.io/"+key]
	if !ok {
		return 0, nil
	}
	seconds, err := strconv.ParseUint(value, 10, 63)
	if err != nil || seconds == 0 || seconds > uint64(math.MaxInt64/time.Second) {
		return 0, fmt.Errorf("invalid %s value %q", key, value)
	}
	return time.Duration(seconds) * time.Second, nil
}

// upstreamConn refreshes the deadline at each socket operation, including
// operations after a WebSocket upgrade.
type upstreamConn struct {
	net.Conn
	readTimeout, sendTimeout time.Duration
	readingResponse          atomic.Bool
}

// Go reads from the connection while it is still sending the request body.
// Start the response timeout after the upload finishes or a response begins.
func withUpstreamReadTimeout(r *http.Request) *http.Request {
	var conn atomic.Pointer[upstreamConn]
	start := func() {
		if c := conn.Load(); c != nil && c.readingResponse.CompareAndSwap(false, true) {
			c.SetReadDeadline(time.Now().Add(c.readTimeout))
		}
	}
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			raw := info.Conn
			if tc, ok := raw.(*tls.Conn); ok {
				raw = tc.NetConn()
			}
			c, _ := raw.(*upstreamConn)
			conn.Store(c)
		},
		WroteRequest:         func(httptrace.WroteRequestInfo) { start() },
		GotFirstResponseByte: start,
	}
	return r.WithContext(httptrace.WithClientTrace(r.Context(), trace))
}

func (c *upstreamConn) Read(p []byte) (int, error) {
	if c.readingResponse.Load() {
		if err := c.SetReadDeadline(time.Now().Add(c.readTimeout)); err != nil {
			return 0, err
		}
	}
	return c.Conn.Read(p)
}

func (c *upstreamConn) Write(p []byte) (int, error) {
	if c.sendTimeout > 0 {
		if err := c.SetWriteDeadline(time.Now().Add(c.sendTimeout)); err != nil {
			return 0, err
		}
	}
	return c.Conn.Write(p)
}

var grpcTransport = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Prior-knowledge h2c starts directly on the backend connection.
	transport.Proxy = nil
	transport.Protocols = new(http.Protocols)
	transport.Protocols.SetUnencryptedHTTP2(true)
	return transport
}()

func newBackendProxy(backend *url.URL, annotations map[string]string) *backendProxy {
	target := *backend
	transport := http.DefaultTransport.(*http.Transport)
	if target.Scheme == "grpc" {
		target.Scheme = "http"
		transport = grpcTransport
	}
	p := &backendProxy{handler: httputil.NewSingleHostReverseProxy(&target)}
	p.handler.Transport = transport
	p.handler.ErrorHandler = proxyError
	p.handler.ModifyResponse = observeUpstreamResponse

	var err error
	if v, ok := annotations["nginx.ingress.kubernetes.io/proxy-body-size"]; ok {
		if p.bodyLimit, err = nginxSize(v); err != nil {
			p.configErr = fmt.Errorf("proxy-body-size: %w", err)
			return p
		}
	}
	var headerLimit int64
	if v, ok := annotations["nginx.ingress.kubernetes.io/proxy-buffer-size"]; ok {
		headerLimit, err = nginxSize(v)
		if err != nil || headerLimit == 0 {
			p.configErr = fmt.Errorf("invalid proxy-buffer-size %q", v)
			return p
		}
	}
	readTimeout, readErr := proxyTimeout(annotations, "proxy-read-timeout")
	sendTimeout, sendErr := proxyTimeout(annotations, "proxy-send-timeout")
	p.configErr = errors.Join(readErr, sendErr)
	if p.configErr != nil || (readTimeout == 0 && sendTimeout == 0 && headerLimit == 0) {
		return p
	}
	transport = transport.Clone()
	p.dedicatedTransport = transport
	p.handler.Transport = transport
	// The proxy streams the response body. Only the upstream response
	// headers need to fit in memory before forwarding begins.
	transport.MaxResponseHeaderBytes = headerLimit
	p.readTimeout = readTimeout > 0
	if readTimeout != 0 || sendTimeout != 0 {
		dial := transport.DialContext
		// Each timed connection belongs to one request. A pooled connection
		// could already be waiting on a read deadline from the previous one.
		transport.DisableKeepAlives = true
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &upstreamConn{Conn: conn, readTimeout: readTimeout, sendTimeout: sendTimeout}, nil
		}
	}
	return p
}

func proxyError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusBadGateway
	var limitErr *http.MaxBytesError
	var netErr net.Error
	switch {
	case errors.As(err, &limitErr):
		status = http.StatusRequestEntityTooLarge
	case errors.As(err, &netErr) && netErr.Timeout():
		status = http.StatusGatewayTimeout
	}
	slog.Warn("upstream request failed", "err", err)
	ingressError(w, r, status, http.StatusText(status))
}

func (p *backendProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p.configErr != nil {
		slog.Error("invalid proxy configuration", "err", p.configErr)
		ingressError(w, r, http.StatusServiceUnavailable, "invalid proxy configuration")
		return
	}
	if p.bodyLimit > 0 {
		if r.ContentLength > p.bodyLimit {
			ingressError(w, r, http.StatusRequestEntityTooLarge, http.StatusText(http.StatusRequestEntityTooLarge))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, p.bodyLimit)
	}
	if p.readTimeout {
		r = withUpstreamReadTimeout(r)
	}
	if access := accessLogFrom(r); access != nil {
		r = access.traceUpstream(r)
		defer access.endUpstream()
	}
	p.handler.ServeHTTP(w, r)
}
