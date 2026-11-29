// Package estate reads an estate.yaml, the profile that names one estate and
// bounds what a process may read and send. One estate per process.
package estate

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Estate is the part of estate.yaml the process needs so far. Later tickets add
// sources, providers and the privacy boundary.
type Estate struct {
	Name string `yaml:"name"`
}

// Load reads and parses the estate file at path.
func Load(path string) (*Estate, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var e Estate
	if err := yaml.Unmarshal(raw, &e); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &e, nil
}
