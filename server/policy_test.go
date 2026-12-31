package server

import (
	"context"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Xe/hythlodaeus/watcher"
	networking "k8s.io/api/networking/v1"
)

func TestRoutePolicyAuth(t *testing.T) {
	t.Parallel()
	const authFile = "tester:$apr1$/VIjy4Ly$NTc3NNdBiRcIR0AfQfQSV1\n"
	for _, tt := range []struct {
		name, file, user, pass, kind string
		want                         int
	}{
		{"bcrypt", "tester:$2y$04$Tg7A0EgLC8aE599nxea9M.u883Gn8d6lfDIvauC3xdPdWd7aMhDji", "tester", "valid", "basic", 200},
		{"apr1", authFile, "tester", "valid", "basic", 200},
		{"wrong password", authFile, "tester", "no", "basic", 401},
		{"unknown user", authFile, "nobody", "valid", "basic", 401},
		{"missing credentials", authFile, "", "", "basic", 401},
		{"missing secret", "", "tester", "valid", "basic", 503},
		{"malformed file", authFile + "broken", "tester", "valid", "basic", 503},
		{"unsupported hash", "tester:unknown", "tester", "unknown", "basic", 503},
		{"malformed bcrypt", authFile + "someone:$2b$bad", "tester", "valid", "basic", 503},
		{"malformed apr1", authFile + "someone:$apr1$salt$", "tester", "valid", "basic", 503},
		{"malformed sha", authFile + "someone:{SHA}bad", "tester", "valid", "basic", 503},
		{"malformed salted sha", authFile + "someone:{SSHA}bad", "tester", "valid", "basic", 503},
		{"missing auth type", authFile, "tester", "valid", "", 503},
		{"unsupported auth type", authFile, "tester", "valid", "digest", 503},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ing := &networking.Ingress{}
			ing.Annotations = map[string]string{
				policyAnnotation + "auth-type":  tt.kind,
				policyAnnotation + "auth-realm": "Private documents",
				watcher.AuthSecretAnnotation:    "auth",
			}
			p := newRoutePolicy(watcher.IngressPayload{Ingress: ing, AuthFile: []byte(tt.file)})
			req := httptest.NewRequest(http.MethodGet, "https://host.test/", nil)
			req.Header.Set("Accept", "text/html")
			if tt.user != "" {
				req.SetBasicAuth(tt.user, tt.pass)
			}
			w := httptest.NewRecorder()
			allowed := p.allow(w, req)
			if tt.want >= 400 && w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
				t.Error("expected HTML auth error")
			}
			if allowed != (tt.want == 200) || w.Code != tt.want {
				t.Errorf("allow = %v, code = %d, want status %d", allowed, w.Code, tt.want)
			}
			if tt.want == 401 && w.Header().Get("WWW-Authenticate") != `Basic realm="Private documents"` {
				t.Errorf("challenge = %q", w.Header().Get("WWW-Authenticate"))
			}
		})
	}
}

func TestRoutePolicyRedirect(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, setting, tlsHost, request string
		want                            bool
	}{
		{"http without tls", "", "", "http://host.test/", false},
		{"matching tls host", "", "host.test", "http://host.test/", true},
		{"different tls host", "", "elsewhere.test", "http://host.test/", false},
		{"wildcard tls host", "", "*.example.test", "http://host.example.test/", true},
		{"wildcard only one label", "", "*.example.test", "http://foo.host.example.test/", false},
		{"explicit true", "true", "", "http://host.test/", true},
		{"explicit false", "false", "host.test", "http://host.test/", false},
		{"https", "true", "host.test", "https://host.test/", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ing := &networking.Ingress{}
			ing.Annotations = map[string]string{}
			if tt.setting != "" {
				ing.Annotations[policyAnnotation+"ssl-redirect"] = tt.setting
			}
			if tt.tlsHost != "" {
				ing.Spec.TLS = []networking.IngressTLS{{Hosts: []string{tt.tlsHost}}}
			}
			p := newRoutePolicy(watcher.IngressPayload{Ingress: ing})
			req := httptest.NewRequest(http.MethodPost, tt.request, nil)
			w := httptest.NewRecorder()
			if allowed := p.allow(w, req); allowed == tt.want {
				t.Errorf("allow = %v, want redirect %v", allowed, tt.want)
			}
			if tt.want && w.Code != http.StatusPermanentRedirect {
				t.Errorf("status = %v", w.Code)
			}
		})
	}
}

func TestHTTPRedirectBeforeAuth(t *testing.T) {
	t.Parallel()
	route := ingressRoute("web", "host.test", "/", networking.PathTypePrefix)
	route.Ingress.Annotations = map[string]string{
		policyAnnotation + "auth-type":    "basic",
		policyAnnotation + "ssl-redirect": "true",
	}
	s := New()
	s.Update(&watcher.Payload{Ingresses: []watcher.IngressPayload{route}})
	req := httptest.NewRequest(http.MethodPost, "http://host.test:80/path%2Fpart?file=a%20b", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != 308 || w.Header().Get("Location") != "https://host.test/path%2Fpart?file=a%20b" {
		t.Fatalf("got status %d location %q", w.Code, w.Header().Get("Location"))
	}
	req = httptest.NewRequest(http.MethodGet, "https://host.test/", nil)
	w = httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != 503 {
		t.Errorf("HTTPS request with missing auth secret returned %d", w.Code)
	}
}

func TestAuthSecretRotation(t *testing.T) {
	t.Parallel()
	route := ingressRoute("web", "host.test", "/", networking.PathTypePrefix)
	route.Ingress.Annotations = map[string]string{
		policyAnnotation + "auth-type": "basic",
		watcher.AuthSecretAnnotation:   "auth",
	}
	secret := &core.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: route.Ingress.Namespace, Name: "auth"},
		Data: map[string][]byte{"auth": []byte("tester:$apr1$/VIjy4Ly$NTc3NNdBiRcIR0AfQfQSV1\n")},
	}
	other := secret.DeepCopy()
	other.Namespace = "other"
	client := fake.NewSimpleClientset(route.Ingress, secret, other)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	updates := make(chan *watcher.Payload)
	w := watcher.New(client, func(p *watcher.Payload) {
		select {
		case updates <- p:
		case <-ctx.Done():
		}
	})
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("watcher: %v", err)
		}
	}()
	await := func(oldCode, newCode int) {
		t.Helper()
		for {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for auth status %d / %d", oldCode, newCode)
			case p := <-updates:
				rt := NewRoutingTable(p)
				route, err := rt.getRoute("host.test", "/")
				if err != nil {
					t.Fatal(err)
				}
				status := func(password string) int {
					r := httptest.NewRequest(http.MethodGet, "https://host.test/", nil)
					r.SetBasicAuth("tester", password)
					w := httptest.NewRecorder()
					route.policy.allow(w, r)
					return w.Code
				}
				if status("valid") == oldCode && status("rotated") == newCode {
					return
				}
			}
		}
	}
	await(200, 401)
	secrets := client.CoreV1().Secrets(secret.Namespace)
	rotated := secret.DeepCopy()
	rotated.Data["auth"] = []byte("tester:{SHA}tj9vGhn7EbdIiWOsEW4MX0OI6Fs=\n")
	if _, err := secrets.Update(ctx, rotated, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	await(401, 200)
	if err := secrets.Delete(ctx, secret.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	await(503, 503)
}
