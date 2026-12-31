package server

import "net/http"

const (
	DefaultMaxHeaderValueSize         = 16 << 10
	DefaultMaxRequestHeaderValuesSize = 640 << 10
)

type config struct {
	maxHeaderBytes             int
	maxHeaderValueSize         int64
	maxRequestHeaderValuesSize int64
	useProxyProtocol           bool
	managementBind             string
	httpBind                   string
	httpsBind                  string
}

func defaultConfig() *config {
	return &config{
		maxHeaderBytes:             http.DefaultMaxHeaderBytes,
		maxHeaderValueSize:         DefaultMaxHeaderValueSize,
		maxRequestHeaderValuesSize: DefaultMaxRequestHeaderValuesSize,
		managementBind:             "127.0.0.1:9090",
		httpBind:                   ":80",
		httpsBind:                  ":443",
	}
}

// An Option modifies the config.
type Option func(*config)

func WithHTTPBind(httpBind string) Option {
	return func(cfg *config) {
		cfg.httpBind = httpBind
	}
}

func WithHTTPSBind(httpsBind string) Option {
	return func(cfg *config) {
		cfg.httpsBind = httpsBind
	}
}

// WithManagementBind sets the address for health checks and metrics.
func WithManagementBind(addr string) Option {
	return func(cfg *config) { cfg.managementBind = addr }
}

// WithProxyProtocol requires HAProxy PROXY headers on HTTP and HTTPS connections.
// Enable this only when these listeners are reachable exclusively by trusted proxies.
func WithProxyProtocol(enabled bool) Option {
	return func(cfg *config) { cfg.useProxyProtocol = enabled }
}

// WithMaxHeaderBytes sets net/http's parser limit on both ingress listeners.
func WithMaxHeaderBytes(n int) Option {
	return func(cfg *config) { cfg.maxHeaderBytes = n }
}

// WithHeaderLimits sets the byte limits for incoming values per header name and per request.
func WithHeaderLimits(perHeader, perRequest int64) Option {
	return func(cfg *config) {
		cfg.maxHeaderValueSize = perHeader
		cfg.maxRequestHeaderValuesSize = perRequest
	}
}
