package config

import "fmt"

// LabMap is the inline labs mapping of config.yml, keyed by lab name.
//
// Each entry is decoded on its own, so an entry with a type error (for
// example topology.nodes: abc) does not fail the whole config load. That
// entry is kept as a placeholder Lab that carries its decode error and its
// raw value instead. Lab resolution reports the error as that lab's
// LabConfigError, with the line and column the decoder gives, and saving the
// config writes the raw value back unchanged. Decoding stays as permissive
// as the rest of config.yml, so an unknown key inside an inline lab is still
// ignored rather than rejected.
type LabMap map[string]*Lab

// inlineLabSlot decodes one inline labs entry, keeping a decode failure
// instead of returning it.
type inlineLabSlot struct {
	lab *Lab
}

// UnmarshalYAML decodes the entry into a Lab. On failure it records the
// error and the entry's generic value on a placeholder Lab and returns nil,
// so the rest of the config still loads.
func (s *inlineLabSlot) UnmarshalYAML(unmarshal func(any) error) error {
	var lab Lab
	if err := unmarshal(&lab); err != nil {
		placeholder := &Lab{decodeErr: err}
		var raw any
		if rerr := unmarshal(&raw); rerr == nil {
			placeholder.decodeRaw = raw
			if m, ok := raw.(map[string]any); ok {
				if name, ok := scalarName(m["name"]); ok {
					placeholder.Name = name
				}
			}
		}
		s.lab = placeholder
		return nil
	}
	s.lab = &lab
	return nil
}

// UnmarshalYAML decodes the labs mapping one entry at a time. Only a labs
// value that is not a mapping at all fails the load.
func (m *LabMap) UnmarshalYAML(unmarshal func(any) error) error {
	var slots map[string]*inlineLabSlot
	if err := unmarshal(&slots); err != nil {
		return err
	}
	if slots == nil {
		*m = nil
		return nil
	}
	out := make(LabMap, len(slots))
	for key, slot := range slots {
		if slot == nil {
			out[key] = nil
			continue
		}
		out[key] = slot.lab
	}
	*m = out
	return nil
}

// MarshalYAML writes every entry back, and an entry that failed to decode
// as the raw value it was read from, so saving the config never drops or
// rewrites a broken inline lab. An entry that failed to decode and has no
// raw value to write back fails the marshal, so it is never saved as null.
func (m LabMap) MarshalYAML() (any, error) {
	broken := false
	for _, lab := range m {
		if lab != nil && lab.decodeErr != nil {
			broken = true
			break
		}
	}
	if !broken {
		return map[string]*Lab(m), nil
	}
	out := make(map[string]any, len(m))
	for key, lab := range m {
		if lab != nil && lab.decodeErr != nil {
			if lab.decodeRaw == nil {
				return nil, fmt.Errorf("the inline labs entry %q failed to decode and its value cannot be written back; fix or remove it in the config file", key)
			}
			out[key] = lab.decodeRaw
			continue
		}
		out[key] = lab
	}
	return out, nil
}
