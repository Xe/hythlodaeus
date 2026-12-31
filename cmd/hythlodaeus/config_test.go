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

func TestHeaderLimitsConfig(t *testing.T) {
	for _, tt := range []struct {
		name, yaml                    string
		perHeader, perRequest, parser byteSize
	}{
		{"no file", "", 16384, 655360, 1 << 20},
		{"empty mapping", "{}", 16384, 655360, 1 << 20},
		{"decimal exponent", "maxHeaderValueSize: 1.2e3", 1200, 655360, 1 << 20},
		{"milli", "maxHeaderValueSize: 1000m", 1, 655360, 1 << 20},
		{"raw bytes", "maxHeaderValueSize: 1000", 1000, 655360, 1 << 20},
		{"quantity", "maxRequestHeaderValuesSize: 1Mi", 16384, 1048576, 1 << 20},
		{"equal limits", "maxHeaderValueSize: 1.5Ki\nmaxRequestHeaderValuesSize: 1536", 1536, 1536, 1 << 20},
		{"parser limit", "maxHeaderBytes: 32Ki", 16384, 655360, 32768},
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
			if err != nil {
				t.Fatal(err)
			}
			if cfg.MaxHeaderBytes != tt.parser || cfg.MaxHeaderValueSize != tt.perHeader || cfg.MaxRequestHeaderValuesSize != tt.perRequest {
				t.Errorf("unexpected config: %+v", cfg)
			}
		})
	}
}

func TestInvalidHeaderLimits(t *testing.T) {
	for _, input := range []string{
		"maxHeaderBytes: 0",
		"maxHeaderBytes: 1.5",
		"maxHeaderBytes: 2Gi",
		"maxHeaderValueSize: invalid",
		"maxHeaderValueSize: -1",
		"maxHeaderValueSize: 0",
		"maxHeaderValueSize: 1.5",
		"maxHeaderValueSize: 16383.9999999999",
		"maxHeaderValueSize: 1e4294967296",
		"maxHeaderValueSize: 1e-4294967296",
		"maxHeaderValueSize: 0.99999999999999Ki",
		"maxRequestHeaderValuesSize: 8Ei",
		"maxRequestHeaderValuesSize: 9223372036854775808",
		"maxRequestHeaderValuesSize: 1Ki",
	} {
		t.Run(input, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadConfig(path); err == nil {
				t.Fatal("accepted invalid header limits")
			}
		})
	}
}
