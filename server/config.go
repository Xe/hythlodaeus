package server

type config struct {
	useProxyProtocol bool
	managementBind   string
	httpBind         string
	httpsBind        string
}

func defaultConfig() *config {
	return &config{
		managementBind: "127.0.0.1:9090",
		httpBind:       ":80",
		httpsBind:      ":443",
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
