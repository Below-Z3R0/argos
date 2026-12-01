package registry

import "fmt"

// The catalogue has exactly one default per task. The embedded catalogue
// declares it with `default: true`; the user file can move it to another
// model of the same task, but it can never leave a task without one.
//
// Two defaults in the same task make Default(task) ambiguous: it would
// answer by slice order, which is an accident and not a decision. No
// default at all makes it fail with ErrNotFound, which reads like a bug in
// the catalogue when it is a bug in the file.
//
// Who can move the default:
//
//   - the "overrides" section, for any model of the catalogue.
//   - the "models" section, for an id the catalogue does not have. That entry
//     is the user's own model, not a copy of the catalogue.
//
// The "models" section cannot move the default of an id the catalogue
// already has: that section is what `argosctl models sync` writes, a copy of
// the catalogue, and a copy left by an older version must not bring back a
// default the catalogue no longer has.

// defaultClaims records who asked for the default of each task while the
// user file is merged.
type defaultClaims struct {
	models    map[string]string // task -> id, from the "models" section
	override  map[string]string // task -> id, from the "overrides" section
	demotions []defaultDemotion // models that gave up the default
	losers    []defaultLoser
}

// defaultDemotion is a model that asks to stop being the default of its
// task.
type defaultDemotion struct {
	task string
	id   string
}

// defaultLoser is a claim that did not take the default of its task.
type defaultLoser struct {
	task   string
	id     string
	winner string
	reason string
}

// newDefaultClaims returns the claims of an empty user file.
func newDefaultClaims() *defaultClaims {
	return &defaultClaims{
		models:   map[string]string{},
		override: map[string]string{},
	}
}

// claimModel registers the default of a task claimed by the "models"
// section. It reports false when the task was already claimed there.
func (d *defaultClaims) claimModel(task, id string) bool {
	if prev, ok := d.models[task]; ok {
		d.losers = append(d.losers, defaultLoser{
			task: task, id: id, winner: prev,
			reason: "otro modelo del archivo ya lo reclama",
		})
		return false
	}
	d.models[task] = id
	return true
}

// claimOverride registers the default of a task claimed by the "overrides"
// section. It reports false when that section already claimed the task.
//
// An override wins over a claim of the "models" section: "models" is what
// the tool writes, "overrides" is what the user writes.
func (d *defaultClaims) claimOverride(task, id string) bool {
	if prev, ok := d.override[task]; ok {
		d.losers = append(d.losers, defaultLoser{
			task: task, id: id, winner: prev,
			reason: "otro override del archivo ya lo reclama",
		})
		return false
	}
	if prev, ok := d.models[task]; ok {
		d.losers = append(d.losers, defaultLoser{
			task: task, id: prev, winner: id,
			reason: "lo reclama un override del archivo",
		})
	}
	d.override[task] = id
	return true
}

// demote registers that a model gives up the default of its task.
func (d *defaultClaims) demote(id, task string) {
	d.demotions = append(d.demotions, defaultDemotion{task: task, id: id})
}

// isDemoted reports whether a model asked to stop being the default.
func (d *defaultClaims) isDemoted(id string) bool {
	for _, dem := range d.demotions {
		if dem.id == id {
			return true
		}
	}
	return false
}

// winner returns the model that holds the default of each task: the claim of
// the "overrides" section if there is one, the claim of the "models"
// section otherwise.
func (d *defaultClaims) winner() map[string]string {
	out := make(map[string]string, len(d.models)+len(d.override))
	for task, id := range d.models {
		out[task] = id
	}
	for task, id := range d.override {
		out[task] = id
	}
	return out
}

// applyDefaultClaims leaves exactly one default per task and reports the
// claims that did not take it.
//
// The default of a task is the model that claimed it. Without a claim the
// entry that already had it keeps it, and when the task has none the first
// entry of the task takes it: the catalogue always answers Default(task).
//
// A demotion is refused when it would leave the task without a default: the
// catalogue guarantees a default per task, so the request cannot be
// honoured and the user is told.
func (c *Catalog) applyDefaultClaims(claims *defaultClaims) []string {
	winners := claims.winner()
	var warns []string
	for _, l := range claims.losers {
		warns = append(warns, fmt.Sprintf(
			"el modelo %q no queda como default de la tarea %q: lo reclama %q (%s)",
			l.id, l.task, l.winner, l.reason))
	}
	for _, task := range c.Tasks() {
		holder, claimed := winners[task]
		switch {
		case claimed && claims.isDemoted(holder):
			warns = append(warns, fmt.Sprintf(
				"el modelo %q reclama el default de la tarea %q y también lo rechaza: el default no cambia",
				holder, task))
			holder = ""
		case claimed:
		default:
			holder = c.defaultOf(task)
		}
		if holder == "" {
			// Nobody claimed it, or the claim contradicts itself: the
			// entry that had it keeps it, and a task without any default
			// gets the first of its entries so Default(task) answers.
			holder = c.defaultOf(task)
			if holder == "" {
				holder = c.firstOfTask(task)
				warns = append(warns, fmt.Sprintf(
					"ningún modelo de la tarea %q reclama el default: %q queda como default",
					task, holder))
			}
		}
		if claims.isDemoted(holder) {
			warns = append(warns, fmt.Sprintf(
				"el modelo %q no puede dejar de ser el default de la tarea %q sin que otro modelo lo sea",
				holder, task))
		}
		c.setDefault(task, holder)
	}
	return warns
}

// setDefault leaves the given model as the only default of its task.
func (c *Catalog) setDefault(task, holder string) {
	for i := range c.Models {
		if c.Models[i].Task == task {
			c.Models[i].Default = c.Models[i].ID == holder
		}
	}
}

// defaultOf returns the id of the entry of a task marked as its default, in
// catalogue order. It returns "" when the task has none.
func (c *Catalog) defaultOf(task string) string {
	for _, m := range c.Models {
		if m.Task == task && m.Default {
			return m.ID
		}
	}
	return ""
}

// firstOfTask returns the first entry of a task, in catalogue order.
func (c *Catalog) firstOfTask(task string) string {
	for _, m := range c.Models {
		if m.Task == task {
			return m.ID
		}
	}
	return ""
}
