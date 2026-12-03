package watcher

import (
	"bytes"
	"context"
	"crypto/tls"
	"testing"
	"time"

	core "k8s.io/api/core/v1"
	networking "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/util/cert"
)

func TestClassChangeAndCertificateRenewal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const namespace = "apps"
	const host = "app.example.test"
	class := "internal"
	ing := &networking.Ingress{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "app"},
		Spec:       networking.IngressSpec{IngressClassName: &class, TLS: []networking.IngressTLS{{Hosts: []string{host}, SecretName: "cert"}}},
	}
	makeSecret := func() (*core.Secret, []byte) {
		t.Helper()
		crt, key, err := cert.GenerateSelfSignedCertKey(host, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		pair, err := tls.X509KeyPair(crt, key)
		if err != nil {
			t.Fatal(err)
		}
		return &core.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "cert"}, Data: map[string][]byte{"tls.crt": crt, "tls.key": key}}, pair.Certificate[0]
	}

	secret, leaf := makeSecret()
	client := fake.NewSimpleClientset(ing, secret)
	updates := make(chan *Payload)
	w := New(client, func(p *Payload) {
		select {
		case updates <- p:
		case <-ctx.Done():
		}
	}, WithIngressClass(class))
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	defer func() { cancel(); <-done }()
	await := func(want []byte) {
		t.Helper()
		for {
			select {
			case p := <-updates:
				if want == nil {
					if len(p.Ingresses) == 0 && len(p.TLSCertificates) == 0 {
						return
					}
				} else if pair := p.TLSCertificates[namespace+"/cert"]; len(p.Ingresses) == 1 && pair != nil && bytes.Equal(pair.Certificate[0], want) {
					return
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for updated ingress and certificate snapshot")
			}
		}
	}
	await(leaf)
	renewed, nextLeaf := makeSecret()
	if _, err := client.CoreV1().Secrets(namespace).Update(ctx, renewed, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	await(nextLeaf)
	changed := ing.DeepCopy()
	other := "external"
	changed.Spec.IngressClassName = &other
	if _, err := client.NetworkingV1().Ingresses(namespace).Update(ctx, changed, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	await(nil)
}
