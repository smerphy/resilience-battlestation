package discovery

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// definitionsFile is the YAML document that configures connectors.
type definitionsFile struct {
	Connectors []struct {
		Name      string         `yaml:"name"`
		Kind      string         `yaml:"kind"`
		Mode      string         `yaml:"mode"`
		Interval  string         `yaml:"interval"`
		SecretRef string         `yaml:"secret_ref"`
		Enabled   *bool          `yaml:"enabled"`
		Config    map[string]any `yaml:"config"`
	} `yaml:"connectors"`
}

// LoadDefinitions reads connector definitions from a YAML file.
func LoadDefinitions(path string) ([]Definition, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file definitionsFile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(file.Connectors) == 0 {
		return nil, fmt.Errorf("%s: no connectors defined", path)
	}
	defs := make([]Definition, 0, len(file.Connectors))
	for _, c := range file.Connectors {
		d := Definition{Name: c.Name, Kind: c.Kind, Mode: c.Mode, SecretRef: c.SecretRef, Enabled: c.Enabled == nil || *c.Enabled}
		if c.Config == nil {
			c.Config = map[string]any{}
		}
		if d.Config, err = json.Marshal(c.Config); err != nil {
			return nil, fmt.Errorf("%s: connector %s: config: %w", path, c.Name, err)
		}
		if c.Interval != "" {
			interval, err := time.ParseDuration(c.Interval)
			if err != nil {
				return nil, fmt.Errorf("%s: connector %s: interval: %w", path, c.Name, err)
			}
			seconds := interval.Seconds()
			d.IntervalSeconds = &seconds
		}
		defs = append(defs, d)
	}
	return defs, nil
}
