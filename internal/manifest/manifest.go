// Package manifest records what has been indexed: which file produced which
// chunks. It is the control plane for incremental indexing, not a copy of the
// vectors.
package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
)

var bucket = []byte("files")

// ErrCorruptValue marks a record whose stored value cannot be decoded. It is
// not a database failure: the database is fine, that one value is damaged.
// The distinction matters because the first is repairable (delete that entry)
// and the second is not.
//
// A damaged value is not an error for the caller: Get reports it as an absent
// record so the file gets reindexed (BUG-7), and AllWithCorrupt names the key
// so the operator sees it. This marker is the name of that class of damage; a
// failure of the store itself is marked with ErrDatabase instead (BUG-8).
var ErrCorruptValue = errors.New("corrupt value")

// ErrDatabase marks a failure of the store itself: the database is closed,
// the disk failed, the file is not a usable base. It is not a damaged record:
// the entries are fine and must not be deleted because of it.
var ErrDatabase = errors.New("database failure")

// ChunkRef is the identity and content hash of one indexed chunk.
type ChunkRef struct {
	ID   string `json:"id"`
	Hash string `json:"hash"`
}

// FileState is what one file left in the index.
type FileState struct {
	Rel     string     `json:"rel"`
	Hash    string     `json:"hash"`
	MTime   int64      `json:"mtime"`
	Size    int64      `json:"size"`
	Model   string     `json:"model"`
	Chunks  []ChunkRef `json:"chunks"`
	Indexed time.Time  `json:"indexed_at"`
}

// Manifest is the bbolt-backed store of file states.
type Manifest struct {
	db *bolt.DB
}

// Open opens (or creates) the manifest at path.
func Open(path string) (*Manifest, error) {
	// The manifest lives under data/<collection>/, which may not exist yet.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("manifest: create directory: %w", err)
	}
	db, err := bolt.Open(path, 0o644, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		// bbolt devuelve "timeout" pelado: un manifiesto abierto en otro proceso
		// es la causa habitual y el mensaje tiene que decirlo.
		return nil, fmt.Errorf("manifest: open %s: %w (otro proceso puede tenerlo abierto)", path, err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		_, e := tx.CreateBucketIfNotExists(bucket)
		return e
	})
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("manifest: bucket: %w", err)
	}
	return &Manifest{db: db}, nil
}

// Close closes the database.
func (m *Manifest) Close() error { return m.db.Close() }

// Get returns the state of a file.
//
// The key is the identity of a record: the rel of the returned state is
// always the one that was asked for, even when the copy stored inside the
// value disagrees. The disagreement is reported as a warning, because a
// record that names a file it does not belong to is a damaged record.
//
// A stored value that cannot be decoded is treated as an absent record: the
// value is damaged data, not a database failure, so Get reports found=false
// with no error and the file gets reindexed. AllWithCorrupt still names the
// key so the operator can see the damage, and the next Put repairs the
// record. Only a real failure of the database is an error, and it is marked
// with ErrDatabase, never with ErrCorruptValue: a failed store does not
// make the entry damaged, and the caller must not delete it because of it
// (BUG-8).
func (m *Manifest) Get(rel string) (FileState, bool, error) {
	var st FileState
	found := false
	damaged := false
	err := m.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucket).Get([]byte(rel))
		if raw == nil {
			return nil
		}
		if uerr := json.Unmarshal(raw, &st); uerr != nil {
			damaged = true
			return nil
		}
		found = true
		return nil
	})
	if err != nil {
		// The store failed. That is not a damaged value: the entry may be
		// perfectly healthy and the caller must not treat it as repairable.
		return FileState{}, false, fmt.Errorf("manifest: get %s: %w: %w", rel, ErrDatabase, err)
	}
	if damaged {
		// Un registro danado existe pero no es usable: Get lo trata como
		// ausente para que el archivo se reindexe (BUG-7). AllWithCorrupt
		// sigue nombrando la clave para que el operador lo vea.
		return FileState{}, false, nil
	}
	if found {
		st.Rel = recordRel(rel, st)
	}
	return st, found, nil
}

// Put stores the state of a file.
func (m *Manifest) Put(st FileState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("manifest: put %s: %w", st.Rel, err)
	}
	if err := m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte(st.Rel), raw)
	}); err != nil {
		return fmt.Errorf("manifest: put %s: %w", st.Rel, err)
	}
	return nil
}

// Delete removes a file from the manifest.
func (m *Manifest) Delete(rel string) error {
	if err := m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Delete([]byte(rel))
	}); err != nil {
		return fmt.Errorf("manifest: delete %s: %w", rel, err)
	}
	return nil
}

// All returns every recorded file, used to detect removals.
func (m *Manifest) All() ([]FileState, error) {
	all, corrupt, err := m.AllWithCorrupt()
	if err != nil {
		return nil, err
	}
	for _, rel := range corrupt {
		slog.Warn("manifest: skipped a corrupt record", "rel", rel)
	}
	return all, nil
}

// AllWithCorrupt also returns the keys of the records it could not decode. One
// damaged value must not block the prune of every other file: the record is
// skipped and reported, and the database keeps working.
func (m *Manifest) AllWithCorrupt() ([]FileState, []string, error) {
	var out []FileState
	var corrupt []string
	err := m.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).ForEach(func(k, v []byte) error {
			var st FileState
			if err := json.Unmarshal(v, &st); err != nil {
				corrupt = append(corrupt, string(k))
				return nil
			}
			st.Rel = recordRel(string(k), st)
			out = append(out, st)
			return nil
		})
	})
	if err != nil {
		return nil, nil, fmt.Errorf("manifest: all: %w: %w", ErrDatabase, err)
	}
	return out, corrupt, nil
}

// recordRel returns the rel of a record. The key is the identity of a
// record; the rel stored inside the value is a copy of it. When the two
// disagree the key wins and the divergence is reported: the prune reasons
// about the file that the key names, and a record that names another one is
// damage that must not pass in silence.
func recordRel(key string, st FileState) string {
	if st.Rel != key {
		slog.Warn("manifest: the rel in the value does not match the key", "key", key, "rel", st.Rel)
	}
	return key
}
