package config

import (
	"fmt"
)

// LabProvenance reports where the lab named name is defined: the literal
// string "config.yml (inline)" when it comes from cfg.Labs, or the path of
// the included file it is loaded from (cfg.Include / cfg.LabsDir glob
// expansion). It walks the same sources in the same order ResolveLabSet
// does, and for a duplicated name it reports the first source, which is
// also what LabSet.Provenance records. A sibling lab file that cannot be
// parsed never makes this fail, because one broken lab must not hide where
// another lab comes from.
//
// It returns a "not found" error when name matches no source.
func LabProvenance(cfg *Config, configPath, name string) (string, error) {
	if cfg == nil {
		return "", fmt.Errorf("lab provenance: config is nil")
	}
	if name == "" {
		return "", fmt.Errorf("lab provenance: name is required")
	}

	entries, err := collectLabEntries(cfg, configPath)
	if err != nil {
		return "", fmt.Errorf("lab provenance: %w", err)
	}

	for _, e := range entries {
		if e.name == name {
			return e.source, nil
		}
	}

	return "", fmt.Errorf("lab provenance: lab %q not found in config.yml or any included file", name)
}
