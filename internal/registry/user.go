package registry

// The user catalogue is an optional overlay over the embedded one. This file
// holds the parsing of that overlay: how it is read, what it can override
// and what happens when it is broken.

import (
	"fmt"
	"os"
	"strings"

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
	user, ovs, warns, err := parseUserFile(data)
	for i, w := range warns {
		warns[i] = fmt.Sprintf("%s: %s", path, w)
	}
	if err != nil {
		return nil, warns, fmt.Errorf("parse %s: %w", path, err)
	}
	base, err := Load()
	if err != nil {
		return nil, warns, err
	}
	// The catalogue before the merge: it tells which ids the user added and
	// which ones the merge only pinned.
	snapshot, err := Load()
	if err != nil {
		return nil, warns, err
	}
	// An entry the catalogue cannot use is dropped with a warning instead of
	// taking the whole file down: the user's other pins keep working.
	kept, dropped := dropUnusableModels(user.Models, base)
	user.Models = kept
	for _, w := range dropped {
		warns = append(warns, fmt.Sprintf("%s: %s", path, w))
	}
	claims := newDefaultClaims()
	base.merge(*user, claims)
	mergeWarns, err := base.mergeOverrides(ovs, claims)
	for _, w := range mergeWarns {
		warns = append(warns, fmt.Sprintf("%s: %s", path, w))
	}
	if err != nil {
		return nil, warns, fmt.Errorf("%s: %w", path, err)
	}
	for _, w := range base.applyDefaultClaims(claims) {
		warns = append(warns, fmt.Sprintf("%s: %s", path, w))
	}
	for _, w := range ignoredMetadata(snapshot, base, user) {
		warns = append(warns, fmt.Sprintf("%s: %s", path, w))
	}
	if err := base.Validate(); err != nil {
		return nil, warns, fmt.Errorf("%s: %w", path, err)
	}
	return base, warns, nil
}

// dropUnusableModels removes the entries of the user's "models" section that
// the catalogue cannot use.
//
// An embedding model without dims cannot produce vectors: the entry would
// end up in the catalogue with EffectiveDims() == 0 and the error would
// surface in the embedder. The entry is dropped with a warning and the rest
// of the file keeps working: an unusable entry must not cost the user the
// pins of the other models.
//
// Only the entries that are otherwise fine are dropped. An entry with
// another mistake (no name, an unknown task) stays: the file is ignored as
// a whole, which is what has always happened with a broken entry.
//
// The ids the catalogue already has are left alone: their metadata is not
// taken (see BUG-2), so their dims are the catalogue's.
func dropUnusableModels(models []Model, base *Catalog) ([]Model, []string) {
	out := make([]Model, 0, len(models))
	var warns []string
	for _, m := range models {
		if _, err := base.Get(m.ID); err == nil {
			// An id the catalogue already has: only its pins are taken.
			out = append(out, m)
			continue
		}
		if checkModel(m) == nil {
			if missingDims(m) {
				warns = append(warns, fmt.Sprintf(
					"el modelo %q no declara specs.dims y no se puede agregar: un modelo de embedding necesita sus dims",
					m.ID))
				continue
			}
			if reason := defaultDimsReason(m); reason != "" {
				warns = append(warns, fmt.Sprintf(
					"el modelo %q no se puede agregar: %s", m.ID, reason))
				continue
			}
		}
		out = append(out, m)
	}
	return out, warns
}

// parseUserFile parses a user catalogue: a "models" list of entries and an
// "overrides" list of metadata changes for models that already exist.
//
// The two sections have different jobs. "models" adds entries and pins; its
// metadata is ignored for the ids the catalogue already has, because that
// section is what `argosctl models sync` writes: a copy of the catalogue.
// "overrides" is what the user writes by hand to change a model that is
// already there.
func parseUserFile(data []byte) (*Catalog, []override, []string, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, nil, nil, err
	}
	if root.Kind == 0 {
		// An empty file is an empty catalogue.
		return &Catalog{}, nil, nil, nil
	}
	doc := &root
	if doc.Kind == yaml.DocumentNode {
		if len(doc.Content) == 0 {
			return &Catalog{}, nil, nil, nil
		}
		doc = doc.Content[0]
	}
	if doc.Kind != yaml.MappingNode {
		return nil, nil, nil, fmt.Errorf("the catalogue must be a mapping")
	}
	cat := &Catalog{}
	var ovs []override
	var warns []string
	for i := 0; i+1 < len(doc.Content); i += 2 {
		key, val := doc.Content[i], doc.Content[i+1]
		switch key.Value {
		case "version":
			if err := val.Decode(&cat.Version); err != nil {
				return nil, nil, nil, err
			}
		case "updated":
			if err := val.Decode(&cat.Updated); err != nil {
				return nil, nil, nil, err
			}
		case "models":
			var models []Model
			if err := val.Decode(&models); err != nil {
				return nil, nil, nil, err
			}
			cat.Models, warns = dedupeIDs(models, warns)
		case "overrides":
			var parsed []override
			if err := val.Decode(&parsed); err != nil {
				return nil, nil, nil, err
			}
			ovs, warns = dedupeOverrides(parsed, warns)
		}
	}
	return cat, ovs, warns, nil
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

// dedupeOverrides keeps the first override of every id and reports the
// repeats, with the same rule as the entries: the first one wins whole.
func dedupeOverrides(ovs []override, warns []string) ([]override, []string) {
	seen := make(map[string]bool, len(ovs))
	out := make([]override, 0, len(ovs))
	for _, o := range ovs {
		if o.ID != "" && seen[o.ID] {
			warns = append(warns, fmt.Sprintf("override duplicado %q: se conserva el primero", o.ID))
			continue
		}
		seen[o.ID] = true
		out = append(out, o)
	}
	return out, warns
}

// ignoredMetadata names the metadata the user's "models" section sets for a
// model the catalogue already has and the merge does not apply.
//
// The metadata of an existing id is not taken from the "models" section: a
// stale copy of the catalogue must not resurrect old tiers or RAM budgets.
// The change is not silent, though: the user is told which field was
// dropped and that "overrides" is where it goes.
func ignoredMetadata(snapshot, merged *Catalog, user *Catalog) []string {
	var warns []string
	for _, m := range user.Models {
		if _, err := snapshot.Get(m.ID); err != nil {
			// A new id: the whole entry was taken.
			continue
		}
		got, err := merged.Get(m.ID)
		if err != nil {
			continue
		}
		fields := droppedFields(m, got)
		if len(fields) == 0 {
			continue
		}
		warns = append(warns, fmt.Sprintf(
			"el modelo %q define %s y no se aplica: usá overrides: para cambiar el metadata de un modelo del catálogo",
			m.ID, strings.Join(fields, ", ")))
	}
	return warns
}

// droppedFields lists the metadata the user set that the merged catalogue
// does not have. Only the fields the user actually set are compared: a
// field left out of the entry is not a change.
func droppedFields(want, got Model) []string {
	var out []string
	str := func(name, a, b string) {
		if a != "" && a != b {
			out = append(out, name)
		}
	}
	boolean := func(name string, a, b bool) {
		if a && !b {
			out = append(out, name)
		}
	}
	number := func(name string, a, b int) {
		if a != 0 && a != b {
			out = append(out, name)
		}
	}
	str("name", want.Name, got.Name)
	str("task", want.Task, got.Task)
	str("tier", want.Tier, got.Tier)
	boolean("default", want.Default, got.Default)
	str("family", want.Family, got.Family)
	str("license", want.License, got.License)
	str("homepage", want.Homepage, got.Homepage)
	str("notes", want.Notes, got.Notes)
	str("query_instruction", want.QueryInstruction, got.QueryInstruction)
	str("rerank_format", want.RerankFormat, got.RerankFormat)
	str("prefixes.query", want.Prefixes.Query, got.Prefixes.Query)
	str("prefixes.passage", want.Prefixes.Passage, got.Prefixes.Passage)
	str("specs.params", want.Specs.Params, got.Specs.Params)
	number("specs.dims", want.Specs.Dims, got.Specs.Dims)
	number("specs.default_dims", want.Specs.DefaultDims, got.Specs.DefaultDims)
	number("specs.max_tokens", want.Specs.MaxTokens, got.Specs.MaxTokens)
	str("specs.pooling", want.Specs.Pooling, got.Specs.Pooling)
	str("specs.quant", want.Specs.Quant, got.Specs.Quant)
	number("specs.ram_mb", want.Specs.RAMMB, got.Specs.RAMMB)
	number("specs.disk_mb", want.Specs.DiskMB, got.Specs.DiskMB)
	number("specs.decoder_layers", want.Specs.DecoderLayers, got.Specs.DecoderLayers)
	number("specs.languages", want.Specs.Languages, got.Specs.Languages)
	boolean("specs.translation", want.Specs.Translation, got.Specs.Translation)
	boolean("specs.mrl", want.Specs.MRL, got.Specs.MRL)
	return out
}
