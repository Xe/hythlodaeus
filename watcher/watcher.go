package watcher

import (
	"context"
	"crypto/tls"
	"log/slog"
	"time"

	networking "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

// A Payload is a collection of Kubernetes data loaded by the watcher.
type Payload struct {
	Ingresses       []IngressPayload
	TLSCertificates map[string]*tls.Certificate
}

// An IngressPayload is an ingress + its service ports.
type IngressPayload struct {
	Ingress      *networking.Ingress
	ServicePorts map[string]map[string]int
	AuthFile     []byte
}

// AuthSecretAnnotation names an htpasswd Secret in the Ingress namespace.
const AuthSecretAnnotation = "nginx.ingress.kubernetes.io/auth-secret"

// A Watcher watches for ingresses in the kubernetes cluster
type Watcher struct {
	className string
	client    kubernetes.Interface
	onChange  func(*Payload)
}

// WithIngressClass selects one Ingress class across all namespaces.
func WithIngressClass(name string) func(*Watcher) {
	return func(w *Watcher) { w.className = name }
}

// New creates a new Watcher. Without options it accepts all classes.
func New(client kubernetes.Interface, onChange func(*Payload), options ...func(*Watcher)) *Watcher {
	w := &Watcher{
		client:   client,
		onChange: onChange,
	}
	for _, option := range options {
		option(w)
	}
	return w
}

func (w *Watcher) accepts(ingress *networking.Ingress) bool {
	if w.className == "" {
		return true
	}
	if ingress.Spec.IngressClassName != nil {
		return *ingress.Spec.IngressClassName == w.className
	}
	return ingress.Annotations["kubernetes.io/ingress.class"] == w.className
}

// Run runs the watcher.
func (w *Watcher) Run(ctx context.Context) error {
	factory := informers.NewSharedInformerFactory(w.client, time.Minute)
	secretLister := factory.Core().V1().Secrets().Lister()
	serviceLister := factory.Core().V1().Services().Lister()
	ingressLister := factory.Networking().V1().Ingresses().Lister()

	addBackend := func(ingressPayload *IngressPayload, backend networking.IngressBackend) {
		slog.Debug("adding backend", "namespace", ingressPayload.Ingress.Namespace, "ingress", ingressPayload.Ingress.Name)
		if backend.Service == nil {
			return
		}
		svc, err := serviceLister.Services(ingressPayload.Ingress.Namespace).Get(backend.Service.Name)
		if err != nil {
			slog.Error("unknown service", "namespace", ingressPayload.Ingress.Namespace, "name", backend.Service.Name, "err", err)
		} else {
			m := make(map[string]int)
			for _, port := range svc.Spec.Ports {
				m[port.Name] = int(port.Port)
			}
			ingressPayload.ServicePorts[svc.Name] = m
		}
	}

	onChange := func() {
		payload := &Payload{
			TLSCertificates: make(map[string]*tls.Certificate),
		}

		ingresses, err := ingressLister.List(labels.Everything())
		if err != nil {
			slog.Error("failed to list ingresses", "err", err)
			return
		}

		for _, ingress := range ingresses {
			if !w.accepts(ingress) {
				continue
			}
			ingressPayload := IngressPayload{
				Ingress:      ingress,
				ServicePorts: make(map[string]map[string]int),
			}
			if name := ingress.Annotations[AuthSecretAnnotation]; name != "" {
				secret, err := secretLister.Secrets(ingress.Namespace).Get(name)
				if err != nil {
					slog.Error("unknown auth secret", "namespace", ingress.Namespace, "name", name, "err", err)
				} else {
					ingressPayload.AuthFile = secret.Data["auth"]
				}
			}
			payload.Ingresses = append(payload.Ingresses, ingressPayload)

			if ingress.Spec.DefaultBackend != nil {
				addBackend(&ingressPayload, *ingress.Spec.DefaultBackend)
			}
			for _, rule := range ingress.Spec.Rules {
				if rule.HTTP == nil {
					continue
				}
				for _, path := range rule.HTTP.Paths {
					addBackend(&ingressPayload, path.Backend)
				}
			}

			for _, rec := range ingress.Spec.TLS {
				if rec.SecretName != "" {
					secret, err := secretLister.Secrets(ingress.Namespace).Get(rec.SecretName)
					if err != nil {
						slog.Error("unknown secret", "namespace", ingress.Namespace, "name", rec.SecretName, "err", err)
						continue
					}

					cert, err := tls.X509KeyPair(secret.Data["tls.crt"], secret.Data["tls.key"])
					if err != nil {
						slog.Error("invalid TLS certificate", "namespace", ingress.Namespace, "name", rec.SecretName, "err", err)
						continue
					}

					payload.TLSCertificates[ingress.Namespace+"/"+rec.SecretName] = &cert
				}
			}
		}

		w.onChange(payload)
	}

	// Serialize snapshots so an older rebuild cannot republish a revoked route.
	changed := make(chan struct{}, 1)
	notify := func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	handler := cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { notify() },
		UpdateFunc: func(any, any) { notify() },
		DeleteFunc: func(any) { notify() },
	}
	for _, informer := range []cache.SharedIndexInformer{
		factory.Core().V1().Secrets().Informer(),
		factory.Networking().V1().Ingresses().Informer(),
		factory.Core().V1().Services().Informer(),
	} {
		if _, err := informer.AddEventHandler(handler); err != nil {
			return err
		}
	}
	factory.Start(ctx.Done())
	defer factory.Shutdown()
	for _, synced := range factory.WaitForCacheSync(ctx.Done()) {
		if !synced {
			return ctx.Err()
		}
	}
	onChange()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
			// Coalesce bursts while bounding the time before publishing a change.
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
			}
			onChange()
		}
	}
}
