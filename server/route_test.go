package server

import (
	"github.com/Xe/hythlodaeus/watcher"
	networking "k8s.io/api/networking/v1"
	"testing"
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
