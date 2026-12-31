package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Xe/hythlodaeus/watcher"
	"github.com/exaring/ja4plus"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
)

// A Server serves HTTP pages.
type Server struct {
	cfg          *config
	routingTable atomic.Value
	ja4m         *ja4plus.JA4Middleware

	ready    *Event
	serving  atomic.Bool
	requests atomic.Uint64
	updates  atomic.Uint64
}

// New creates a new Server.
func New(options ...Option) *Server {
	cfg := defaultConfig()
	for _, o := range options {
		o(cfg)
	}
	s := &Server{
		cfg:   cfg,
		ready: NewEvent(),
		ja4m:  &ja4plus.JA4Middleware{},
	}
	s.routingTable.Store(NewRoutingTable(nil))
	return s
}

// Run runs the server.
func (s *Server) Run(ctx context.Context) error {
	management, err := net.Listen("tcp", s.cfg.managementBind)
	if err != nil {
		return fmt.Errorf("listen for health and metrics: %w", err)
	}
	return s.run(ctx, management)
}

func (s *Server) run(ctx context.Context, management net.Listener) error {
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error {
		srv := &http.Server{Handler: s.managementHandler(), ReadHeaderTimeout: 5 * time.Second}
		return serveListener(ctx, srv, management)
	})
	group.Go(func() error {
		s.ready.Wait(ctx)
		if ctx.Err() != nil {
			return nil
		}
		plain, err := net.Listen("tcp", s.cfg.httpBind)
		if err != nil {
			return fmt.Errorf("listen for HTTP: %w", err)
		}
		secure, err := net.Listen("tcp", s.cfg.httpsBind)
		if err != nil {
			plain.Close()
			return fmt.Errorf("listen for HTTPS: %w", err)
		}
		tlsServer := &http.Server{
			Handler:   s.ja4m.Wrap(s),
			ConnState: s.ja4m.ConnStateCallback,
			TLSConfig: &tls.Config{
				GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
					return s.routingTable.Load().(*RoutingTable).GetCertificate(hello.ServerName)
				},
				GetConfigForClient: func(chi *tls.ClientHelloInfo) (*tls.Config, error) {
					s.ja4m.StoreFingerprintFromClientHello(chi)
					return nil, nil
				},
			},
		}
		data, dataCtx := errgroup.WithContext(ctx)
		s.serving.Store(true)
		defer s.serving.Store(false)
		data.Go(func() error { return s.serveIngress(dataCtx, &http.Server{Handler: s}, plain) })
		data.Go(func() error { return s.serveIngress(dataCtx, tlsServer, secure) })
		return data.Wait()
	})
	return group.Wait()
}

func serveListener(ctx context.Context, srv *http.Server, ln net.Listener) error {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		drain, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(drain); err != nil {
			srv.Close()
		}
	})
	slog.Info("serving", "address", ln.Addr(), "tls", srv.TLSConfig != nil)
	var err error
	if srv.TLSConfig != nil {
		err = srv.ServeTLS(ln, "", "")
	} else {
		err = srv.Serve(ln)
	}
	if !stop() {
		<-done
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) headersTooLarge(r *http.Request) bool {
	// HTTP/2 can copy the first regular Host into r.Host when :authority
	// is absent. Count it with the other Host fields in that case.
	total := int64(len(r.Host))
	if r.ProtoMajor == 2 && r.Header.Get("Host") == r.Host {
		total = 0
	}
	if total > s.cfg.maxHeaderValueSize || total > s.cfg.maxRequestHeaderValuesSize {
		return true
	}
	for _, values := range r.Header {
		var size int64
		for _, value := range values {
			n := int64(len(value))
			size += n
			total += n
			if size > s.cfg.maxHeaderValueSize || total > s.cfg.maxRequestHeaderValuesSize {
				return true
			}
		}
	}
	return false
}

// ServeHTTP serves an HTTP request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	reqID := uuid.Must(uuid.NewV7()).String()

	ja4 := ja4plus.JA4FromContext(r.Context())
	access := newAccessLog(r, reqID, ja4)
	r = r.WithContext(context.WithValue(r.Context(), accessLogKey{}, access))
	var status int
	var written int64
	completed := false
	hijacked := false
	defer func() { access.log(r.Context(), status, written, completed, hijacked) }()
	w = observeResponse(w, &status, &written, &hijacked)
	defer func() {
		if recoverValue := recover(); recoverValue != nil {
			panic(recoverValue)
		}
		completed = true
	}()
	if s.headersTooLarge(r) {
		http.Error(w, "request header fields too large", http.StatusRequestHeaderFieldsTooLarge)
		return
	}

	r.Header.Del("X-Tls-Fingerprint-Ja4")
	if ja4 != "" {
		r.Header.Set("X-Tls-Fingerprint-Ja4", ja4)
	}

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	r.Header.Set("X-Forwarded-Host", r.Host)
	r.Header.Set("X-Forwarded-Proto", scheme)
	r.Header.Set("X-Forwarded-Scheme", scheme)
	r.Header.Set("X-Request-Id", reqID)
	r.Header.Set("X-Scheme", scheme)
	r.Header.Set("X-HTTP-Protocol", r.Proto)

	route, err := s.routingTable.Load().(*RoutingTable).getRoute(r.Host, r.URL.Path)
	if err != nil {
		ingressError(w, r, http.StatusNotFound, "upstream server not found")
		return
	}
	access.upstreamName = route.upstreamName
	if route.url != nil {
		access.backend = route.url.String()
	}
	if !route.policy.allow(w, r) {
		return
	}
	route.proxy.ServeHTTP(w, r)
}

// Update updates the server with new ingress rules.
func (s *Server) Update(payload *watcher.Payload) {
	previous := s.routingTable.Swap(NewRoutingTable(payload)).(*RoutingTable)
	for _, routes := range previous.backendsByHost {
		for _, route := range routes {
			if transport := route.proxy.dedicatedTransport; transport != nil {
				transport.CloseIdleConnections()
			}
		}
	}
	s.updates.Add(1)
	s.ready.Set()
}
