// Package db manages the independent bases: each one has a source folder, a
// collection, a model and its own manifest.
package db

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Meta is the identity of a base. It never changes after creation.
type Meta struct {
	Name         string    `json:"name"`
	Source       string    `json:"source"`
	Collection   string    `json:"collection"`
	Model        string    `json:"model"`
	Dims         int       `json:"dims"`
	Quantization string    `json:"quantization"`
	Created      time.Time `json:"created"`
}

// Manager owns the dbs directory.
type Manager struct {
	Root string
}

// New returns a manager rooted at root.
func New(root string) *Manager { return &Manager{Root: root} }

// Dir is where a base lives.
func (m *Manager) Dir(name string) string { return filepath.Join(m.Root, name) }

// ManifestPath is the bbolt file of a base.
func (m *Manager) ManifestPath(name string) string {
	return filepath.Join(m.Dir(name), "manifest.db")
}

// validName reports whether name can be a directory name inside the root:
// no path separators, not "." and not "..". Every base lives in a single
// directory under the root, so any other name is either a typo or a way out
// of the root.
func validName(name string) bool {
	return name != "" && name != "." && name != ".." && name == filepath.Base(name)
}

// Get reads one base.
func (m *Manager) Get(name string) (Meta, error) {
	if !validName(name) {
		// A name that is not a directory name cannot be a base: the caller
		// sees "not found", not a broken request.
		return Meta{}, fmt.Errorf("db: invalid name %q: %w", name, fs.ErrNotExist)
	}
	data, err := os.ReadFile(filepath.Join(m.Dir(name), "meta.json"))
	if err != nil {
		return Meta{}, fmt.Errorf("db %s: %w", name, err)
	}
	var meta Meta
	if err := json.Unmarshal(data, &meta); err != nil {
		return Meta{}, fmt.Errorf("db %s: %w", name, err)
	}
	// The directory is the identity of a base. The name inside meta.json can
	// disagree (a hand-edited file, a copy of another base): trusting it made
	// `db rm` delete the wrong directory, after the collection was already
	// gone. The directory always wins.
	meta.Name = name
	return meta, nil
}

// baseInfo is a base directory under the root: its name, its metadata, and
// the error that made it unreadable (nil when the metadata parsed).
type baseInfo struct {
	name string
	meta Meta
	err  error
}

// bases lists every base under the root, including the ones whose metadata
// cannot be read.
//
// A directory with a meta.json is a base even when that file is corrupt: the
// overlap rule cannot be built on a list that skips them, because a base we
// cannot see is a base we cannot rule out. Directories without a meta.json
// are not bases and are skipped, same as List does.
func (m *Manager) bases() ([]baseInfo, error) {
	entries, err := os.ReadDir(m.Root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []baseInfo
	for _, e := range entries {
		if !isBaseDir(filepath.Join(m.Root, e.Name())) {
			continue
		}
		name := e.Name()
		meta, err := m.Get(name)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue // no meta.json: not a base
			}
			out = append(out, baseInfo{name: name, err: err})
			continue
		}
		out = append(out, baseInfo{name: name, meta: meta})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

// isBaseDir reports whether path is a directory, following symlinks.
//
// os.ReadDir reports the type of the link, not of the target: a symlink to a
// directory is not a directory for DirEntry.IsDir(). Following the link is
// what makes List() and Get() agree about which bases exist.
func isBaseDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// List returns every base, sorted by name.
func (m *Manager) List() ([]Meta, error) {
	entries, err := os.ReadDir(m.Root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Meta
	for _, e := range entries {
		if !isBaseDir(filepath.Join(m.Root, e.Name())) {
			continue
		}
		meta, err := m.Get(e.Name())
		if err != nil {
			continue // an incomplete directory is not a base
		}
		out = append(out, meta)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Create registers a base. If the name is taken, a short random suffix is
// appended and the final name is returned.
func (m *Manager) Create(meta Meta) (Meta, error) { return m.create(meta, false) }

// CreateGeneration registers a new generation over the same source, which is
// exactly what a model change needs: the old base stays searchable.
func (m *Manager) CreateGeneration(meta Meta) (Meta, error) { return m.create(meta, true) }

func (m *Manager) create(meta Meta, allowSameSource bool) (Meta, error) {
	if meta.Source == "" {
		return Meta{}, fmt.Errorf("db: source is required")
	}
	if abs, err := filepath.Abs(meta.Source); err == nil {
		meta.Source = abs
	}
	if st, err := os.Stat(meta.Source); err != nil || !st.IsDir() {
		return Meta{}, fmt.Errorf("db: source %s is not a directory", meta.Source)
	}
	// The corpus cannot contain the root of the bases: the base would index
	// its own meta.json and its own manifest.db, and the manifest is
	// rewritten while the indexer walks the corpus.
	root := resolvePath(m.Root)
	source := resolvePath(meta.Source)
	if within(root, source) {
		return Meta{}, fmt.Errorf("db: el corpus %s contiene la raíz de bases %s", meta.Source, m.Root)
	}
	if meta.Name == "" {
		meta.Name = Slugify(filepath.Base(meta.Source))
	} else {
		// A name given by hand is checked before being slugified: it has to
		// be a directory name inside the root, the same one Remove accepts.
		// Without this check Create could write a base that the API is then
		// unable to delete (and, with "..", outside the root).
		if !validName(meta.Name) {
			return Meta{}, fmt.Errorf("db: invalid name %q", meta.Name)
		}
		// The same name derives the same way whether it comes from the flag
		// or from the folder. It also keeps the collection name legal for
		// Qdrant: "argos_Mi Base" is not a valid collection.
		meta.Name = Slugify(meta.Name)
	}
	// "all" is the CLI's word for every base, so a base with that name can
	// never be indexed: `index --db all` reads it as the keyword and recurses
	// into itself. Refusing it here is the only place that covers both the
	// flag and the folder name.
	if meta.Name == "all" {
		return Meta{}, fmt.Errorf("db: %q está reservado para «todas las bases» en el CLI", meta.Name)
	}
	// Two bases must not cover the same tree: indexing a folder twice wastes
	// embeddings and makes search return duplicates.
	//
	// The comparison runs against every base, including the ones whose
	// metadata is corrupt: a base we cannot read is a base we cannot rule
	// out, and letting it through is how the same corpus gets indexed twice.
	existing, err := m.bases()
	if err != nil {
		// The root itself could not be read: there is no list of bases to
		// compare against, so the overlap rule cannot be applied. Failing
		// open here is how the same corpus gets indexed twice.
		return Meta{}, fmt.Errorf("db: no se puede validar la superposición: no se pudo leer %s: %w", m.Root, err)
	}
	for _, other := range existing {
		if other.err != nil {
			return Meta{}, fmt.Errorf("db: no se puede validar la superposición: la base %s tiene el meta.json ilegible: %w",
				other.name, other.err)
		}
		// A stored path that no longer exists cannot be compared with
		// anything: the corpus may have moved, and the new corpus may be
		// that same content under a new path. Failing closed here is what
		// keeps the rule from letting the same tree in twice.
		if other.meta.Source != "" {
			if _, err := os.Stat(other.meta.Source); err != nil {
				return Meta{}, fmt.Errorf("db: la base %s apunta a un origen que ya no existe (%s): quítala antes de crear otra base",
					other.name, other.meta.Source)
			}
		}
		// The comparison runs on resolved paths: "/data/vault" and
		// "/data/alias -> /data/vault" are the same tree, and indexing it
		// twice is exactly what the rule exists to prevent.
		newSource := resolvePath(meta.Source)
		otherSource := resolvePath(other.meta.Source)
		if allowSameSource && otherSource == newSource {
			continue // generation of the same corpus
		}
		if within(newSource, otherSource) || within(otherSource, newSource) {
			return Meta{}, fmt.Errorf("db: %s se superpone con la base %s (%s)", meta.Source, other.meta.Name, other.meta.Source)
		}
	}
	meta.Name = m.unique(meta.Name)
	if meta.Collection == "" {
		meta.Collection = "argos_" + meta.Name
	}
	// One collection, one base. Two bases over the same collection mix the
	// vectors of two models and, worse, `db rm` of one deletes the index of
	// the other.
	for _, other := range existing {
		if other.meta.Collection != "" && other.meta.Collection == meta.Collection {
			return Meta{}, fmt.Errorf("db: la colección %s ya la usa la base %s", meta.Collection, other.name)
		}
	}
	if meta.Created.IsZero() {
		meta.Created = time.Now().UTC()
	}
	dir := m.Dir(meta.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Meta{}, err
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return Meta{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), data, 0o644); err != nil {
		return Meta{}, err
	}
	return meta, nil
}

// Remove deletes the metadata directory. The collection is the caller's job:
// this package does not talk to Qdrant.
// Remove deletes a base. It does not read meta.json first: a base whose
// metadata is corrupt is exactly the one the operator needs to remove, and
// requiring a valid file made it impossible to delete from the CLI.
func (m *Manager) Remove(name string) error {
	if !validName(name) {
		return fmt.Errorf("db: invalid name %q", name)
	}
	dir := m.Dir(name)
	link, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("db %s: %w", name, err)
	}
	if link.Mode()&os.ModeSymlink != 0 {
		return m.removeSymlink(name, dir)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("db %s: %w", name, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("db %s: not a directory", name)
	}
	// Existence of meta.json is what makes a directory a base. Its content is
	// not checked on purpose: a corrupt base is exactly the one that has to be
	// removable. But a random directory under the data root is not a base and
	// does not get deleted.
	if _, err := os.Stat(filepath.Join(dir, "meta.json")); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("db %s: not a base (no meta.json)", name)
		}
		return fmt.Errorf("db %s: %w", name, err)
	}
	return os.RemoveAll(dir)
}

// removeSymlink removes a base that lives behind a symlink: the directory the
// link points at (it holds the real meta.json and manifest) and the link.
//
// Removing only the link would leave the real base on disk with a meta.json
// that points to a collection the caller already deleted: a base in halves
// that no command can clean up anymore.
func (m *Manager) removeSymlink(name, dir string) error {
	target, err := filepath.EvalSymlinks(dir)
	if err != nil {
		if os.IsNotExist(err) {
			// A dangling link points nowhere: there is no base behind it, it
			// only occupies the name. Removing it frees the name.
			return os.Remove(dir)
		}
		return fmt.Errorf("db %s: %w", name, err)
	}
	if _, err := os.Stat(filepath.Join(target, "meta.json")); err != nil {
		return fmt.Errorf("db %s: not a base (no meta.json)", name)
	}
	if err := os.RemoveAll(target); err != nil {
		return fmt.Errorf("db %s: %w", name, err)
	}
	return os.Remove(dir)
}

// resolvePath returns the path with every symlink resolved, so two names for
// the same tree compare as the same tree.
//
// When the path does not exist yet (the root of the bases, before the first
// base is created) the deepest existing ancestor is resolved and the missing
// tail is appended, so the comparison stays honest.
func resolvePath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	dir, base := filepath.Split(filepath.Clean(p))
	if dir == "" || base == "" {
		return filepath.Clean(p)
	}
	parent := resolvePath(filepath.Clean(dir))
	if parent == filepath.Clean(dir) {
		return filepath.Clean(p)
	}
	return filepath.Join(parent, base)
}

// within reports whether child is parent or lives under it.
func within(child, parent string) bool {
	// An empty path is not a directory: it contains nothing and is not
	// contained by anything. Without this guard a base whose meta.json has
	// "source": "" would look like the ancestor of every path on disk.
	if child == "" || parent == "" {
		return false
	}
	c := filepath.Clean(child)
	p := filepath.Clean(parent)
	if c == p {
		return true
	}
	// The filesystem root is the ancestor of every absolute path: the
	// separator must not be doubled ("//"), or nothing would be inside it.
	if p == string(filepath.Separator) {
		return strings.HasPrefix(c, p)
	}
	return strings.HasPrefix(c, p+string(filepath.Separator))
}

// unique appends a 4-char suffix until the name is free.
//
// The lookup does not follow symlinks: a dangling symlink still occupies the
// name (the directory it points at does not exist, but the link does), and
// os.Stat would report it as free and let MkdirAll fail with "file exists".
func (m *Manager) unique(name string) string {
	if _, err := os.Lstat(m.Dir(name)); os.IsNotExist(err) {
		return name
	}
	for i := 0; i < 20; i++ {
		buf := make([]byte, 2)
		_, _ = rand.Read(buf)
		candidate := name + "-" + hex.EncodeToString(buf)
		if _, err := os.Lstat(m.Dir(candidate)); os.IsNotExist(err) {
			return candidate
		}
	}
	return fmt.Sprintf("%s-%d", name, time.Now().UnixNano())
}

// accentFolds maps the accented latin letters to their base letter, so the
// accent is transliterated instead of dropped: "Árbol" becomes "arbol" and
// not "rbol". Without it two different folders ("Árbol" and "rbol") collapse
// into the same slug and the second one gets a random suffix, so the name is
// not reproducible.
var accentFolds = map[rune]rune{
	'á': 'a', 'à': 'a', 'ä': 'a', 'â': 'a', 'ã': 'a', 'å': 'a',
	'é': 'e', 'è': 'e', 'ë': 'e', 'ê': 'e',
	'í': 'i', 'ì': 'i', 'ï': 'i', 'î': 'i',
	'ó': 'o', 'ò': 'o', 'ö': 'o', 'ô': 'o', 'õ': 'o',
	'ú': 'u', 'ù': 'u', 'ü': 'u', 'û': 'u',
	'ñ': 'n', 'ç': 'c', 'ý': 'y', 'ÿ': 'y',
}

// Slugify turns a folder name into a usable base name.
func Slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		if base, ok := accentFolds[r]; ok {
			r = base
		}
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || r == ' ' || r == '.':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "base"
	}
	return out
}
