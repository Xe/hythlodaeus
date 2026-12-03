package server

type config struct {
	httpBind  string
	httpsBind string
}

func defaultConfig() *config {
	return &config{
		httpBind:  ":80",
		httpsBind: ":443",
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
