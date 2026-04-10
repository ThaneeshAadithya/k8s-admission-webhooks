// Package config loads and validates webhook server configuration.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds all webhook server configuration.
type Config struct {
	// AllowedRegistries is the list of approved container image registries.
	// Images from other registries will be rejected by the validating webhook.
	AllowedRegistries []string `yaml:"allowedRegistries"`

	// RequiredLabels are labels that every pod must have.
	RequiredLabels []string `yaml:"requiredLabels"`

	// DefaultResources are applied to containers that have no resource requests/limits.
	DefaultResources ResourceDefaults `yaml:"defaultResources"`

	// SidecarInjection controls automatic sidecar injection.
	SidecarInjection SidecarConfig `yaml:"sidecarInjection"`

	// ExemptNamespaces are not subject to webhook enforcement.
	// Always includes: kube-system, cert-manager, monitoring.
	ExemptNamespaces []string `yaml:"exemptNamespaces"`

	// Webhook behaviour flags
	DryRun              bool          `yaml:"dryRun"`              // Log violations but don't reject
	WebhookTimeout      time.Duration `yaml:"webhookTimeout"`      // Max time for webhook decision
	MaxPodsPerNamespace int           `yaml:"maxPodsPerNamespace"` // Quota enforcement (0 = unlimited)
}

type ResourceDefaults struct {
	CPURequest    string `yaml:"cpuRequest"`
	MemoryRequest string `yaml:"memoryRequest"`
	CPULimit      string `yaml:"cpuLimit"`
	MemoryLimit   string `yaml:"memoryLimit"`
}

type SidecarConfig struct {
	Enabled       bool   `yaml:"enabled"`
	Image         string `yaml:"image"`
	Name          string `yaml:"name"`
	CPURequest    string `yaml:"cpuRequest"`
	MemoryRequest string `yaml:"memoryRequest"`
	CPULimit      string `yaml:"cpuLimit"`
	MemoryLimit   string `yaml:"memoryLimit"`
}

// Load reads configuration from a YAML file with env var overrides.
func Load(path string) (*Config, error) {
	cfg := defaultConfig()

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Config file optional — use defaults
			return cfg, nil
		}
		return nil, fmt.Errorf("reading config file %s: %w", path, err)
	}

	// Expand environment variables in the config file
	expanded := os.ExpandEnv(string(data))

	if err := yaml.Unmarshal([]byte(expanded), cfg); err != nil {
		return nil, fmt.Errorf("parsing config file: %w", err)
	}

	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	return cfg, nil
}

func defaultConfig() *Config {
	return &Config{
		AllowedRegistries: []string{
			"ECR_ACCOUNT_ID.dkr.ecr.us-east-1.amazonaws.com",
			"registry.k8s.io",
			"public.ecr.aws",
			"quay.io/prometheus",
		},
		RequiredLabels: []string{"app", "owner"},
		DefaultResources: ResourceDefaults{
			CPURequest:    "100m",
			MemoryRequest: "128Mi",
			CPULimit:      "500m",
			MemoryLimit:   "512Mi",
		},
		SidecarInjection: SidecarConfig{
			Enabled:       true,
			Image:         "fluent/fluent-bit:latest",
			Name:          "log-collector",
			CPURequest:    "10m",
			MemoryRequest: "20Mi",
			CPULimit:      "100m",
			MemoryLimit:   "100Mi",
		},
		ExemptNamespaces: []string{
			"kube-system",
			"kube-public",
			"cert-manager",
			"monitoring",
			"webhook-system",
		},
		DryRun:         false,
		WebhookTimeout: 10 * time.Second,
	}
}

func (c *Config) validate() error {
	if len(c.AllowedRegistries) == 0 {
		return fmt.Errorf("allowedRegistries must not be empty")
	}
	if c.SidecarInjection.Enabled && c.SidecarInjection.Image == "" {
		return fmt.Errorf("sidecarInjection.image must be set when injection is enabled")
	}
	return nil
}

// IsExemptNamespace returns true if the namespace is exempt from webhook enforcement.
func (c *Config) IsExemptNamespace(namespace string) bool {
	for _, ns := range c.ExemptNamespaces {
		if ns == namespace {
			return true
		}
	}
	return false
}
