package server

import (
	"fmt"
	"io"
	"net/http"
)

func (s *Server) managementHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if !s.serving.Load() {
			http.Error(w, "waiting for ingress listeners", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ready\n")
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		routes := 0
		for _, backends := range s.routingTable.Load().(*RoutingTable).backendsByHost {
			routes += len(backends)
		}
		fmt.Fprintf(w, `# HELP hythlodaeus_ingress_requests_total HTTP requests received on ingress listeners.
# TYPE hythlodaeus_ingress_requests_total counter
hythlodaeus_ingress_requests_total %d
# HELP hythlodaeus_routing_updates_total Routing snapshots published since startup.
# TYPE hythlodaeus_routing_updates_total counter
hythlodaeus_routing_updates_total %d
# HELP hythlodaeus_routes Configured routes in the current routing snapshot.
# TYPE hythlodaeus_routes gauge
hythlodaeus_routes %d
`, s.requests.Load(), s.updates.Load(), routes)
	})
	return mux
}
