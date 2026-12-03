package server

import (
	"cmp"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Xe/hythlodaeus/watcher"
	networking "k8s.io/api/networking/v1"
)

const BackendProtocolAnnotation = "kubernetes-simple-ingress-controller/backend-protocol"

// A RoutingTable contains the information needed to route a request.
type RoutingTable struct {
	certificatesByHost map[string]map[string]*tls.Certificate
	backendsByHost     map[string][]routingTableBackend
}

type routingTableBackend struct {
	upstreamName string
	path         string
	pathType     networking.PathType
	legacyPathRE *regexp.Regexp
	url          *url.URL
	policy       routePolicy
	proxy        *backendProxy
}

func (rtb routingTableBackend) matches(path string) bool {
	switch rtb.pathType {
	case networking.PathTypeExact:
		return path == rtb.path
	case networking.PathTypePrefix:
		return rtb.path == "/" || path == rtb.path || strings.HasPrefix(path, rtb.path+"/")
	case networking.PathTypeImplementationSpecific:
		return strings.HasPrefix(path, rtb.path)
	default:
		return rtb.legacyPathRE != nil && rtb.legacyPathRE.MatchString(path)
	}
}

// NewRoutingTable creates a new RoutingTable.
func NewRoutingTable(payload *watcher.Payload) *RoutingTable {
	rt := &RoutingTable{
		certificatesByHost: make(map[string]map[string]*tls.Certificate),
		backendsByHost:     make(map[string][]routingTableBackend),
	}
	rt.init(payload)
	return rt
}

func (rt *RoutingTable) init(payload *watcher.Payload) {
	if payload == nil {
		return
	}
	// Informers do not guarantee list order. Older Ingresses win conflicts;
	// namespace and name break ties for objects created at the same time.
	ingresses := slices.Clone(payload.Ingresses)
	slices.SortFunc(ingresses, func(a, b watcher.IngressPayload) int {
		return cmp.Or(
			a.Ingress.CreationTimestamp.Time.Compare(b.Ingress.CreationTimestamp.Time),
			strings.Compare(a.Ingress.Namespace, b.Ingress.Namespace),
			strings.Compare(a.Ingress.Name, b.Ingress.Name),
		)
	})
	for _, ingressPayload := range ingresses {
		ingress := ingressPayload.Ingress
		policy := newRoutePolicy(ingressPayload)
		for _, rule := range ingress.Spec.Rules {
			host := normalizeHost(rule.Host)
			certs := rt.certificatesByHost[host]
			if certs == nil {
				certs = make(map[string]*tls.Certificate)
				rt.certificatesByHost[host] = certs
			}
			for _, t := range ingress.Spec.TLS {
				cert := payload.TLSCertificates[ingress.Namespace+"/"+t.SecretName]
				if cert == nil {
					continue
				}
				for _, name := range t.Hosts {
					name = normalizeHost(name)
					if certs[name] == nil {
						certs[name] = cert
					}
				}
			}
			if rule.HTTP == nil {
				if ingress.Spec.DefaultBackend != nil {
					rt.addPath(host, networking.HTTPIngressPath{Backend: *ingress.Spec.DefaultBackend}, ingressPayload, policy)
				}
				continue
			}
			for _, path := range rule.HTTP.Paths {
				rt.addPath(host, path, ingressPayload, policy)
			}
		}
	}
	for _, backends := range rt.backendsByHost {
		slices.SortStableFunc(backends, func(a, b routingTableBackend) int {
			if n := cmp.Compare(len(b.path), len(a.path)); n != 0 {
				return n
			}
			if a.pathType == networking.PathTypeExact && b.pathType != networking.PathTypeExact {
				return -1
			}
			if b.pathType == networking.PathTypeExact && a.pathType != networking.PathTypeExact {
				return 1
			}
			return 0
		})
	}
}

func (rt *RoutingTable) addPath(host string, path networking.HTTPIngressPath, ingressPayload watcher.IngressPayload, policy routePolicy) {
	service := path.Backend.Service
	if service == nil {
		return
	}
	ingress := ingressPayload.Ingress
	scheme := cmp.Or(ingress.Annotations["nginx.ingress.kubernetes.io/backend-protocol"], ingress.Annotations[BackendProtocolAnnotation], "http")
	upstream := &url.URL{
		Scheme: strings.ToLower(scheme),
		Host:   fmt.Sprintf("%s.%s.svc.cluster.local", service.Name, ingress.Namespace),
	}
	port := int(service.Port.Number)
	if service.Port.Name != "" {
		port = ingressPayload.ServicePorts[service.Name][service.Port.Name]
	}
	backend := routingTableBackend{path: path.Path, policy: policy, upstreamName: upstreamName(ingress.Namespace, service.Name, service.Port.Name, service.Port.Number)}
	if path.PathType == nil {
		// Keep the historical regexp behavior for legacy paths without a type.
		re, err := regexp.Compile(path.Path)
		if err != nil {
			slog.Error("invalid ingress path", "namespace", ingress.Namespace, "ingress", ingress.Name, "err", err)
			return
		}
		backend.legacyPathRE = re
	} else {
		backend.pathType = *path.PathType
		if backend.pathType == networking.PathTypePrefix {
			backend.path = cmp.Or(strings.TrimRight(path.Path, "/"), "/")
		}
	}
	if port == 0 {
		// Keep ownership of the path while its Service is missing or updating.
		err := fmt.Errorf("unresolved Service port %s/%s %v", ingress.Namespace, service.Name, service.Port)
		backend.proxy = &backendProxy{configErr: err}
	} else {
		upstream.Host += fmt.Sprintf(":%d", port)
		backend.url = upstream
		backend.proxy = newBackendProxy(upstream, ingress.Annotations)
	}
	rt.backendsByHost[host] = append(rt.backendsByHost[host], backend)
}

func normalizeHost(host string) string {
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// wildcardHost returns the wildcard that can cover exactly one DNS label.
func wildcardHost(host string) string {
	label, suffix, ok := strings.Cut(host, ".")
	if !ok || label == "" || suffix == "" {
		return ""
	}
	return "*." + suffix
}

// GetCertificate gets a certificate for the host selected by SNI.
func (rt *RoutingTable) GetCertificate(sni string) (*tls.Certificate, error) {
	host := normalizeHost(sni)
	wildcard := wildcardHost(host)
	for _, ruleHost := range []string{host, wildcard} {
		if ruleHost == "" {
			continue
		}
		certs := rt.certificatesByHost[ruleHost]
		if cert := certs[host]; cert != nil {
			return cert, nil
		}
		if wildcard != "" {
			if cert := certs[wildcard]; cert != nil {
				return cert, nil
			}
		}
	}
	return nil, fmt.Errorf("certificate not found for %s", sni)
}

func (rt *RoutingTable) getRoute(host, path string) (*routingTableBackend, error) {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = normalizeHost(host)
	backends, ok := rt.backendsByHost[host]
	if !ok {
		if wildcard := wildcardHost(host); wildcard != "" {
			backends = rt.backendsByHost[wildcard]
		}
	}
	for i := range backends {
		if backends[i].matches(path) {
			return &backends[i], nil
		}
	}
	return nil, errors.New("backend not found")
}

// GetBackend gets the backend for the given host and path.
func (rt *RoutingTable) GetBackend(host, path string) (*url.URL, error) {
	backend, err := rt.getRoute(host, path)
	if err != nil {
		return nil, err
	}
	if backend.url == nil {
		return nil, backend.proxy.configErr
	}
	return backend.url, nil
}
