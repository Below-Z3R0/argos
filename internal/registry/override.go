package registry

import "fmt"

// The user catalogue can change the metadata of a model that already exists
// in the embedded catalogue. It does it in the "overrides:" section, apart
// from the "models:" section, which only adds entries and pins.
//
// The two sections have different jobs on purpose. "models:" is what
// `argosctl models sync` writes: a copy of the catalogue with the pins
// filled in. Taking its metadata would let a stale copy of the catalogue
// resurrect old tiers and RAM budgets. "overrides:" is a statement of
// intent: the user is saying what the catalogue should say.
//
// Every field of an override is a pointer: an absent field is nil and the
// catalogue value stands, a present field is the user's value even when it
// is the zero value of its type.

// override is one entry of the "overrides:" section.
type override struct {
	ID               string            `yaml:"id"`
	Name             *string           `yaml:"name"`
	Task             *string           `yaml:"task"`
	Tier             *string           `yaml:"tier"`
	Default          *bool             `yaml:"default"`
	Family           *string           `yaml:"family"`
	License          *string           `yaml:"license"`
	Homepage         *string           `yaml:"homepage"`
	Notes            *string           `yaml:"notes"`
	QueryInstruction *string           `yaml:"query_instruction"`
	RerankFormat     *string           `yaml:"rerank_format"`
	Prefixes         *overridePrefixes `yaml:"prefixes"`
	Specs            *overrideSpecs    `yaml:"specs"`
	Files            []File            `yaml:"files"`
}

// overridePrefixes are the prefixes an override can change.
type overridePrefixes struct {
	Query   *string `yaml:"query"`
	Passage *string `yaml:"passage"`
}

// overrideSpecs are the numbers an override can change.
type overrideSpecs struct {
	Params        *string `yaml:"params"`
	Dims          *int    `yaml:"dims"`
	DefaultDims   *int    `yaml:"default_dims"`
	MaxTokens     *int    `yaml:"max_tokens"`
	Pooling       *string `yaml:"pooling"`
	Quant         *string `yaml:"quant"`
	RAMMB         *int    `yaml:"ram_mb"`
	DiskMB        *int    `yaml:"disk_mb"`
	DecoderLayers *int    `yaml:"decoder_layers"`
	Languages     *int    `yaml:"languages"`
	Translation   *bool   `yaml:"translation"`
	MRL           *bool   `yaml:"mrl"`
}

// mergeOverrides applies the user's overrides on top of the catalogue.
//
// An override names a model that already exists: an unknown id is an error,
// because a typo has to be loud instead of silently doing nothing. The
// fields the user did not write keep the catalogue value, and the files of
// an override only carry pins: the catalogue decides where a model is
// downloaded from.
//
// The claims of the "overrides" section are registered in claims, so that
// the default of a task ends up in one place no matter which section asked
// for it.
func (c *Catalog) mergeOverrides(ovs []override, claims *defaultClaims) ([]string, error) {
	var warns []string
	for _, o := range ovs {
		idx := -1
		for i := range c.Models {
			if c.Models[i].ID == o.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return warns, fmt.Errorf("el override del modelo %q no existe en el catálogo", o.ID)
		}
		base := &c.Models[idx]
		// The override is applied to a copy first: one that leaves an
		// embedding model without dims is refused with a warning instead
		// of taking the whole file down.
		trial := *base
		applyOverride(&trial, o)
		if missingDims(trial) {
			warns = append(warns, fmt.Sprintf(
				"el override del modelo %q lo dejaría sin dims: se descarta", o.ID))
			continue
		}
		if reason := defaultDimsReason(trial); reason != "" {
			warns = append(warns, fmt.Sprintf(
				"el override del modelo %q se descarta: %s", o.ID, reason))
			continue
		}
		*base = trial
		for _, f := range o.Files {
			for j := range base.Files {
				if base.Files[j].Dest != f.Dest {
					continue
				}
				if f.SHA256 != "" {
					base.Files[j].SHA256 = f.SHA256
				}
				if f.SizeBytes != 0 {
					base.Files[j].SizeBytes = f.SizeBytes
				}
			}
		}
		if o.Default != nil {
			if *o.Default {
				// The claim is arbitrated together with the rest of
				// the file: the model that wins the task is the only
				// default, and the others lose the flag.
				claims.claimOverride(base.Task, base.ID)
			} else {
				// A demotion without a replacement is refused: the
				// catalogue guarantees a default per task.
				claims.demote(base.ID, base.Task)
			}
		}
	}
	return warns, nil
}

// applyOverride writes the fields the user set over the catalogue entry.
// The fields left out of the override keep the catalogue value.
func applyOverride(base *Model, o override) {
	if o.Name != nil {
		base.Name = *o.Name
	}
	if o.Task != nil {
		base.Task = *o.Task
	}
	if o.Tier != nil {
		base.Tier = *o.Tier
	}
	// The default flag is not applied here: it is arbitrated with the rest
	// of the file, so that the catalogue keeps one default per task.
	if o.Family != nil {
		base.Family = *o.Family
	}
	if o.License != nil {
		base.License = *o.License
	}
	if o.Homepage != nil {
		base.Homepage = *o.Homepage
	}
	if o.Notes != nil {
		base.Notes = *o.Notes
	}
	if o.QueryInstruction != nil {
		base.QueryInstruction = *o.QueryInstruction
	}
	if o.RerankFormat != nil {
		base.RerankFormat = *o.RerankFormat
	}
	if o.Prefixes != nil {
		if o.Prefixes.Query != nil {
			base.Prefixes.Query = *o.Prefixes.Query
		}
		if o.Prefixes.Passage != nil {
			base.Prefixes.Passage = *o.Prefixes.Passage
		}
	}
	if o.Specs != nil {
		if o.Specs.Params != nil {
			base.Specs.Params = *o.Specs.Params
		}
		if o.Specs.Dims != nil {
			base.Specs.Dims = *o.Specs.Dims
		}
		if o.Specs.DefaultDims != nil {
			base.Specs.DefaultDims = *o.Specs.DefaultDims
		}
		if o.Specs.MaxTokens != nil {
			base.Specs.MaxTokens = *o.Specs.MaxTokens
		}
		if o.Specs.Pooling != nil {
			base.Specs.Pooling = *o.Specs.Pooling
		}
		if o.Specs.Quant != nil {
			base.Specs.Quant = *o.Specs.Quant
		}
		if o.Specs.RAMMB != nil {
			base.Specs.RAMMB = *o.Specs.RAMMB
		}
		if o.Specs.DiskMB != nil {
			base.Specs.DiskMB = *o.Specs.DiskMB
		}
		if o.Specs.DecoderLayers != nil {
			base.Specs.DecoderLayers = *o.Specs.DecoderLayers
		}
		if o.Specs.Languages != nil {
			base.Specs.Languages = *o.Specs.Languages
		}
		if o.Specs.Translation != nil {
			base.Specs.Translation = *o.Specs.Translation
		}
		if o.Specs.MRL != nil {
			base.Specs.MRL = *o.Specs.MRL
		}
	}
}
