package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	for _, tt := range []struct {
		name    string
		yaml    string
		all     bool
		class   string
		wantErr bool
	}{
		{"no file requested", "", true, "hythlodaeus", false},
		{"empty mapping", "{}", true, "hythlodaeus", false},
		{"restrict", "watchAllIngressClasses: false", false, "hythlodaeus", false},
		{"custom class", "watchAllIngressClasses: false\ningressClassName: internal", false, "internal", false},
		{"unknown key", "watchAllIngressClass: false", false, "", true},
		{"invalid class", "ingressClassName: ''", false, "", true},
		{"second document", "{}\n---\n{}", false, "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := ""
			if tt.yaml != "" {
				path = filepath.Join(t.TempDir(), "config.yaml")
				if err := os.WriteFile(path, []byte(tt.yaml), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := loadConfig(path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("loadConfig error = %v, wantErr %t", err, tt.wantErr)
			}
			if err == nil && (cfg.WatchAllIngressClasses != tt.all || cfg.IngressClassName != tt.class) {
				t.Errorf("unexpected config: %+v", cfg)
			}
		})
	}
}

func TestProxyProtocolConfig(t *testing.T) {
	for _, value := range []string{"true", "false", "invalid"} {
		t.Run(value, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte("useProxyProtocol: "+value), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := loadConfig(path)
			if value == "invalid" {
				if err == nil {
					t.Fatal("accepted invalid boolean")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.UseProxyProtocol != (value == "true") {
				t.Fatalf("unexpected config: %+v", cfg)
			}
		})
	}
	cfg, err := loadConfig("")
	if err != nil || cfg.UseProxyProtocol {
		t.Fatalf("default must disable PROXY protocol: %+v, %v", cfg, err)
	}
}
