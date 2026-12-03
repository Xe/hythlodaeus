package server

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/Xe/hythlodaeus/watcher"
	networking "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNamedBackendPort(t *testing.T) {
	ingress := &networking.Ingress{}
	ingress.Namespace = "example"
	ingress.Annotations = map[string]string{BackendProtocolAnnotation: "http", "nginx.ingress.kubernetes.io/backend-protocol": "HTTPS"}
	ingress.Spec.Rules = []networking.IngressRule{{Host: "example.test", IngressRuleValue: networking.IngressRuleValue{HTTP: &networking.HTTPIngressRuleValue{Paths: []networking.HTTPIngressPath{{Path: "/", Backend: networking.IngressBackend{Service: &networking.IngressServiceBackend{Name: "web", Port: networking.ServiceBackendPort{Name: "secure"}}}}}}}}}
	rt := NewRoutingTable(&watcher.Payload{Ingresses: []watcher.IngressPayload{{Ingress: ingress, ServicePorts: map[string]map[string]int{"web": {"secure": 8443}}}}})
	backend, err := rt.GetBackend("example.test", "/")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := backend.String(), "https://web.example.svc.cluster.local:8443"; got != want {
		t.Fatalf("backend = %q, want %q", got, want)
	}
}

func ingressRoute(name, host, path string, pathType networking.PathType) watcher.IngressPayload {
	ingress := &networking.Ingress{}
	ingress.Name = name
	ingress.Namespace = "example"
	ingress.Spec.Rules = []networking.IngressRule{{
		Host: host,
		IngressRuleValue: networking.IngressRuleValue{HTTP: &networking.HTTPIngressRuleValue{
			Paths: []networking.HTTPIngressPath{{
				Path:     path,
				PathType: &pathType,
				Backend: networking.IngressBackend{Service: &networking.IngressServiceBackend{
					Name: name,
					Port: networking.ServiceBackendPort{Number: 80},
				}},
			}},
		}},
	}}
	return watcher.IngressPayload{Ingress: ingress}
}

func TestRoutePrecedence(t *testing.T) {
	t.Parallel()
	const host = "app.example.test"
	routes := []watcher.IngressPayload{
		ingressRoute("root", host, "/", networking.PathTypePrefix),
		ingressRoute("api", host, "/api/", networking.PathTypePrefix),
		ingressRoute("exact", host, "/api", networking.PathTypeExact),
		ingressRoute("within", host, "/.within.website", networking.PathTypeImplementationSpecific),
		ingressRoute("wildcard", "*.example.test", "/", networking.PathTypePrefix),
		ingressRoute("newer", host, "/conflict", networking.PathTypePrefix),
		ingressRoute("older", host, "/conflict", networking.PathTypePrefix),
		ingressRoute("z", host, "/tie", networking.PathTypePrefix),
		ingressRoute("a", host, "/tie", networking.PathTypePrefix),
	}
	routes[5].Ingress.CreationTimestamp = metav1.NewTime(time.Unix(2, 0))
	routes[6].Ingress.CreationTimestamp = metav1.NewTime(time.Unix(1, 0))
	first := NewRoutingTable(&watcher.Payload{Ingresses: routes})
	slices.Reverse(routes)
	second := NewRoutingTable(&watcher.Payload{Ingresses: routes})
	for _, tt := range []struct{ name, host, path, want string }{
		{"root", host, "/", "root"},
		{"prefix boundary", host, "/apiary", "root"},
		{"anchored prefix", host, "/other/api", "root"},
		{"exact tie", host, "/api", "exact"},
		{"trailing slash", host, "/api/", "api"},
		{"nested prefix", host, "/api/v1", "api"},
		{"literal implementation prefix", host, "/.within.website/path", "within"},
		{"literal dot", host, "/xwithinXwebsite/path", "root"},
		{"single wildcard label", "foo.example.test", "/", "wildcard"},
		{"wildcard apex", "example.test", "/", ""},
		{"extra wildcard label", "bar.foo.example.test", "/", ""},
		{"case and port", "APP.EXAMPLE.TEST.:443", "/", "root"},
		{"older ingress", host, "/conflict", "older"},
		{"same timestamp", host, "/tie", "a"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, rt := range []*RoutingTable{first, second} {
				backend, err := rt.GetBackend(tt.host, tt.path)
				if tt.want == "" {
					if err == nil {
						t.Fatalf("unexpected backend %v", backend)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				if want := tt.want + ".example.svc.cluster.local:80"; backend.Host != want {
					t.Errorf("backend = %q, want %q", backend.Host, want)
				}
			}
		})
	}
}

func TestWildcardCertificate(t *testing.T) {
	t.Parallel()
	wild := ingressRoute("wild", "*.example.test", "/", networking.PathTypePrefix)
	exact := ingressRoute("exact", "app.example.test", "/", networking.PathTypePrefix)
	wild.Ingress.Spec.TLS = []networking.IngressTLS{{Hosts: []string{"*.example.test"}, SecretName: "wild"}}
	exact.Ingress.Spec.TLS = []networking.IngressTLS{{Hosts: []string{"app.example.test"}, SecretName: "exact"}}
	wildCert, exactCert := new(tls.Certificate), new(tls.Certificate)
	payload := &watcher.Payload{
		Ingresses:       []watcher.IngressPayload{wild, exact, ingressRoute("shared", "shared.example.test", "/", networking.PathTypePrefix)},
		TLSCertificates: map[string]*tls.Certificate{"example/wild": wildCert, "example/exact": exactCert},
	}
	rt := NewRoutingTable(payload)
	for _, tt := range []struct {
		name, host string
		want       *tls.Certificate
	}{
		{"wildcard", "WILD.example.test", wildCert},
		{"exact route using wildcard certificate", "shared.example.test", wildCert},
		{"exact before wildcard", "app.example.test", exactCert},
		{"apex", "example.test", nil},
		{"two labels", "a.b.example.test", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := rt.GetCertificate(tt.host)
			if got != tt.want || (err != nil) != (tt.want == nil) {
				t.Errorf("certificate = %p, err = %v, want %p", got, err, tt.want)
			}
		})
	}
	renewed := new(tls.Certificate)
	payload.TLSCertificates["example/wild"] = renewed
	got, err := NewRoutingTable(payload).GetCertificate("wild.example.test")
	if got != renewed || err != nil {
		t.Errorf("after Secret update, certificate = %p, err = %v, want %p", got, err, renewed)
	}
}

func TestUnavailableNamedPort(t *testing.T) {
	t.Parallel()
	const host = "app.example.test"
	root := ingressRoute("root", host, "/", networking.PathTypePrefix)
	api := ingressRoute("api", host, "/api", networking.PathTypePrefix)
	api.Ingress.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Port = networking.ServiceBackendPort{Name: "web"}
	for _, tt := range []struct {
		name  string
		ports map[string]map[string]int
	}{
		{"missing service", nil},
		{"missing port", map[string]map[string]int{"api": {"other": 8080}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api.ServicePorts = tt.ports
			rt := NewRoutingTable(&watcher.Payload{Ingresses: []watcher.IngressPayload{root, api}})
			if backend, err := rt.GetBackend(host, "/api"); err == nil {
				t.Fatalf("unexpected backend %v", backend)
			}
			route, err := rt.getRoute(host, "/api")
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			route.proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://"+host+"/api", nil))
			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("status = %d, want 503", rec.Code)
			}
		})
	}
}
