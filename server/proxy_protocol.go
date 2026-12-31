package server

import (
	"context"
	"net"
	"net/http"
	"time"

	proxyproto "github.com/pires/go-proxyproto"
)

// serveIngress decodes PROXY headers before HTTP or TLS reads the connection.
func (s *Server) serveIngress(ctx context.Context, srv *http.Server, ln net.Listener) error {
	srv.MaxHeaderBytes = s.cfg.maxHeaderBytes
	if s.cfg.useProxyProtocol {
		ln = &proxyproto.Listener{
			Listener:          ln,
			ReadHeaderTimeout: 5 * time.Second,
			Policy:            func(net.Addr) (proxyproto.Policy, error) { return proxyproto.REQUIRE, nil },
		}
	}
	return serveListener(ctx, srv, ln)
}
