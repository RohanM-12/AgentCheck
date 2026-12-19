// Package benchmark exports SWE-bench predictions, imports official harness
// results as tracecheck eval runs and links instances to recorded agent traces.
package benchmark

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config describes a benchmark run: the dataset slice and the agent variants to score.
type Config struct {
	Name      string    `yaml:"name"`
	Dataset   string    `yaml:"dataset"`
	Split     string    `yaml:"split"`
	Instances []string  `yaml:"instances"`
	Variants  []Variant `yaml:"variants"`
}

// Variant is one agent configuration scored against the benchmark instances.
type Variant struct {
	Name         string `yaml:"name"`
	Model        string `yaml:"model"`
	Prompt       string `yaml:"prompt"`
	SystemPrompt string `yaml:"system_prompt"`
}

// LoadConfig parses and validates a benchmark YAML configuration.
func LoadConfig(data []byte) (*Config, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var config Config
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("parse benchmark config: %w", err)
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &config, nil
}

// LoadConfigFile reads and validates a benchmark YAML configuration from disk.
func LoadConfigFile(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read benchmark config %s: %w", path, err)
	}
	return LoadConfig(data)
}

// Validate reports missing or duplicate configuration fields.
func (c *Config) Validate() error {
	if c == nil {
		return errors.New("benchmark config is required")
	}
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("benchmark config: name is required")
	}
	if len(c.Variants) == 0 {
		return errors.New("benchmark config: at least one variant is required")
	}
	variantNames := make(map[string]struct{}, len(c.Variants))
	for index, variant := range c.Variants {
		name := strings.TrimSpace(variant.Name)
		if name == "" {
			return fmt.Errorf("benchmark config: variant %d requires a name", index+1)
		}
		if _, exists := variantNames[name]; exists {
			return fmt.Errorf("benchmark config: duplicate variant %q", name)
		}
		variantNames[name] = struct{}{}
	}
	seenInstances := make(map[string]struct{}, len(c.Instances))
	for index, instance := range c.Instances {
		instance = strings.TrimSpace(instance)
		if instance == "" {
			return fmt.Errorf("benchmark config: instance %d is empty", index+1)
		}
		if _, exists := seenInstances[instance]; exists {
			return fmt.Errorf("benchmark config: duplicate instance %q", instance)
		}
		seenInstances[instance] = struct{}{}
	}
	return nil
}

// Variant finds a configured variant by name.
func (c *Config) Variant(name string) (*Variant, bool) {
	if c == nil {
		return nil, false
	}
	for index := range c.Variants {
		if c.Variants[index].Name == name {
			return &c.Variants[index], true
		}
	}
	return nil, false
}
