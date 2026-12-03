package main

import (
	"fmt"
	"io"
	"os"

	"gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/util/validation"
)

type controllerConfig struct {
	UseProxyProtocol       bool   `yaml:"useProxyProtocol"`
	WatchAllIngressClasses bool   `yaml:"watchAllIngressClasses"`
	IngressClassName       string `yaml:"ingressClassName"`
}

func loadConfig(path string) (controllerConfig, error) {
	cfg := controllerConfig{WatchAllIngressClasses: true, IngressClassName: "hythlodaeus"}
	if path == "" {
		return cfg, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer f.Close()

	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return cfg, err
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		return cfg, fmt.Errorf("expected one YAML document in %s", path)
	}
	if problems := validation.IsDNS1123Subdomain(cfg.IngressClassName); len(problems) > 0 {
		return cfg, fmt.Errorf("invalid ingressClassName %q: %s", cfg.IngressClassName, problems[0])
	}
	return cfg, nil
}
