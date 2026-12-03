package watcher

import (
	"testing"

	networking "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestIngressClassSelection(t *testing.T) {
	const selected = "hythlodaeus"
	other := "nginx"
	class := selected
	for _, tt := range []struct {
		name     string
		selected string
		field    *string
		legacy   string
		want     bool
	}{
		{"all includes classless", "", nil, "", true},
		{"all includes other", "", &other, "", true},
		{"restricted excludes classless", selected, nil, "", false},
		{"restricted excludes other", selected, &other, "", false},
		{"restricted includes selected", selected, &class, "", true},
		{"legacy fallback", selected, nil, selected, true},
		{"field takes precedence", selected, &other, selected, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := New(nil, nil, WithIngressClass(tt.selected))
			ing := &networking.Ingress{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"kubernetes.io/ingress.class": tt.legacy}},
				Spec:       networking.IngressSpec{IngressClassName: tt.field},
			}
			if got := w.accepts(ing); got != tt.want {
				t.Errorf("accepts = %t, want %t", got, tt.want)
			}
		})
	}
}
