package main

import (
	"fmt"
	"io"
	"math/big"
	"os"
	"regexp"

	"github.com/Xe/hythlodaeus/server"
	"gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
)

type byteSize int64

// Separate the number from its SI suffix or decimal exponent. Parsing the
// entire quantity with ParseQuantity can round fractions or wrap exponents.
var sizePattern = regexp.MustCompile(`^(\+?[0-9.]+)(?:([a-zA-Z]+)|([eE][+-]?[0-9]+))?$`)

func (b *byteSize) UnmarshalYAML(node *yaml.Node) error {
	parts := sizePattern.FindStringSubmatch(node.Value)
	if parts == nil {
		return fmt.Errorf("invalid header size %q", node.Value)
	}
	amount, ok := new(big.Rat).SetString(parts[1] + parts[3])
	if !ok {
		return fmt.Errorf("invalid header size %q", node.Value)
	}
	if parts[2] != "" {
		unit, err := resource.ParseQuantity("1" + parts[2])
		if err != nil {
			return fmt.Errorf("invalid header size %q: %w", node.Value, err)
		}
		multiplier, ok := new(big.Rat).SetString(unit.AsDec().String())
		if !ok {
			return fmt.Errorf("invalid header size unit %q", parts[2])
		}
		amount.Mul(amount, multiplier)
	}
	if amount.Sign() <= 0 || !amount.IsInt() || !amount.Num().IsInt64() {
		return fmt.Errorf("header size %q must be a positive whole number of bytes within range", node.Value)
	}
	*b = byteSize(amount.Num().Int64())
	return nil
}

type controllerConfig struct {
	MaxHeaderValueSize         byteSize `yaml:"maxHeaderValueSize"`
	MaxRequestHeaderValuesSize byteSize `yaml:"maxRequestHeaderValuesSize"`
	UseProxyProtocol           bool     `yaml:"useProxyProtocol"`
	WatchAllIngressClasses     bool     `yaml:"watchAllIngressClasses"`
	IngressClassName           string   `yaml:"ingressClassName"`
}

func loadConfig(path string) (controllerConfig, error) {
	cfg := controllerConfig{
		WatchAllIngressClasses:     true,
		IngressClassName:           "hythlodaeus",
		MaxHeaderValueSize:         server.DefaultMaxHeaderValueSize,
		MaxRequestHeaderValuesSize: server.DefaultMaxRequestHeaderValuesSize,
	}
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
	if cfg.MaxHeaderValueSize > cfg.MaxRequestHeaderValuesSize {
		return cfg, fmt.Errorf("maxHeaderValueSize exceeds maxRequestHeaderValuesSize")
	}
	if problems := validation.IsDNS1123Subdomain(cfg.IngressClassName); len(problems) > 0 {
		return cfg, fmt.Errorf("invalid ingressClassName %q: %s", cfg.IngressClassName, problems[0])
	}
	return cfg, nil
}
