package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"sync/atomic"

	"github.com/Xe/hythlodaeus/watcher"
	"github.com/exaring/ja4plus"
	"github.com/google/uuid"
	"golang.org/x/net/http2"
	"golang.org/x/sync/errgroup"
)

// A Server serves HTTP pages.
type Server struct {
	cfg          *config
	routingTable atomic.Value
	ja4m         *ja4plus.JA4Middleware

	ready *Event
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
	// don't start listening until the first payload
	s.ready.Wait(ctx)

	var eg errgroup.Group
	eg.Go(func() error {
		srv := http.Server{
			Addr:      s.cfg.httpsBind,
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
		slog.Info("starting server", "protocol", "http", "addr", srv.Addr)
		err := srv.ListenAndServeTLS("", "")
		if err != nil {
			return fmt.Errorf("error serving tls: %w", err)
		}
		return nil
	})
	eg.Go(func() error {
		srv := http.Server{
			Addr:    s.cfg.httpBind,
			Handler: s,
		}
		slog.Info("starting server", "protocol", "https", "addr", srv.Addr)
		err := srv.ListenAndServe()
		if err != nil {
			return fmt.Errorf("error serving non-tls: %w", err)
		}
		return nil
	})
	return eg.Wait()
}

// ServeHTTP serves an HTTP request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reqID := uuid.Must(uuid.NewV7()).String()

	ja4 := ja4plus.JA4FromContext(r.Context())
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

	backendURL, err := s.routingTable.Load().(*RoutingTable).GetBackend(r.Host, r.URL.Path)
	if err != nil {
		http.Error(w, "upstream server not found", http.StatusNotFound)
		return
	}
	slog.Info("proxying request", "host", r.Host, "path", r.URL.Path, "backend", backendURL)
	p := httputil.NewSingleHostReverseProxy(backendURL)
	if backendURL.Scheme == "https" {
		p.Transport = &http2.Transport{
			AllowHTTP: true,
		}
	}
	p.ServeHTTP(w, r)
}

// Update updates the server with new ingress rules.
func (s *Server) Update(payload *watcher.Payload) {
	s.routingTable.Store(NewRoutingTable(payload))
	s.ready.Set()
}
