package registry

// The user catalogue is an optional overlay over the embedded one. This file
// holds the parsing of that overlay: how it is read, what it can override
// and what happens when it is broken.

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// loadUserFile parses the user catalogue at path and merges it over the
// embedded catalogue.
//
// It returns the merged catalogue, the warnings worth telling the user about
// and an error when the file cannot be used at all. A missing file is an
// error too: the caller decided to read that path.
func loadUserFile(path string) (*Catalog, []string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	user, warns, err := parseUserFile(data)
	if err != nil {
		return nil, warns, fmt.Errorf("parse %s: %w", path, err)
	}
	for i, w := range warns {
		warns[i] = fmt.Sprintf("%s: %s", path, w)
	}
	base, err := Load()
	if err != nil {
		return nil, warns, err
	}
	base.Merge(*user)
	if err := base.Validate(); err != nil {
		return nil, warns, fmt.Errorf("%s: %w", path, err)
	}
	return base, warns, nil
}

// parseUserFile parses a user catalogue: a "models" list of entries.
func parseUserFile(data []byte) (*Catalog, []string, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, nil, err
	}
	if root.Kind == 0 {
		// An empty file is an empty catalogue.
		return &Catalog{}, nil, nil
	}
	doc := &root
	if doc.Kind == yaml.DocumentNode {
		if len(doc.Content) == 0 {
			return &Catalog{}, nil, nil
		}
		doc = doc.Content[0]
	}
	if doc.Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("the catalogue must be a mapping")
	}
	cat := &Catalog{}
	var warns []string
	for i := 0; i+1 < len(doc.Content); i += 2 {
		key, val := doc.Content[i], doc.Content[i+1]
		switch key.Value {
		case "version":
			if err := val.Decode(&cat.Version); err != nil {
				return nil, nil, err
			}
		case "updated":
			if err := val.Decode(&cat.Updated); err != nil {
				return nil, nil, err
			}
		case "models":
			var models []Model
			if err := val.Decode(&models); err != nil {
				return nil, nil, err
			}
			cat.Models, warns = dedupeIDs(models, warns)
		}
	}
	return cat, warns, nil
}

// dedupeIDs keeps the first entry of every id and reports the repeats.
//
// A repeated id used to collapse in silence: Merge found the first entry on
// the second pass and applied only the pins of the second one, so the
// catalogue ended up with the metadata of one entry and the hashes of
// another. Now the first entry wins whole and the repeat is named, so the
// user knows the file has to be fixed.
func dedupeIDs(models []Model, warns []string) ([]Model, []string) {
	seen := make(map[string]bool, len(models))
	out := make([]Model, 0, len(models))
	for _, m := range models {
		if m.ID != "" && seen[m.ID] {
			warns = append(warns, fmt.Sprintf("id duplicado %q: se conserva la primera entrada", m.ID))
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	return out, warns
}
