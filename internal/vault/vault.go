// Package vault walks the corpus and decides which files belong to an index.
//
// Filters live here, not in the indexer: the same walk feeds dry-runs, counts
// and the future incremental diff.
package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Options decide what is included.
type Options struct {
	// Include is the set of extensions to keep (".md", "pdf"). Empty means all.
	Include []string
	// Exclude removes specific extensions from the included set.
	Exclude []string
	// ExcludeDirs skips directories by base name at any depth.
	ExcludeDirs []string
	// MaxSize skips files larger than this many bytes (0 = no limit).
	MaxSize int64
}

// DefaultOptions is the project default: only Markdown.
func DefaultOptions() Options {
	return Options{
		Include:     []string{".md"},
		ExcludeDirs: []string{".git", ".obsidian", ".rag", ".trash", "node_modules", "venv", ".venv"},
	}
}

// File is one candidate for indexing.
type File struct {
	Path  string // absolute
	Rel   string // relative to the root, slash separated
	Ext   string // lowercase, with dot
	Size  int64
	MTime int64 // unix seconds
}

// NormalizeExt accepts "md", ".MD" or ".md" and returns ".md".
func NormalizeExt(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext == "" {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return ext
}

func normalizeList(values []string) map[string]bool {
	out := map[string]bool{}
	for _, v := range values {
		if v = NormalizeExt(v); v != "" {
			out[v] = true
		}
	}
	return out
}

// dirSet normalizes the excluded directory names the same way the extensions
// are normalized: trimmed and lowercased. The match ignores the case, so the
// default list catches `Node_Modules` and `VENV` too, not only the lowercase
// spelling.
//
// An entry that starts with "/" is a path pattern anchored to the root: it is
// matched against the directory's path relative to the root, not against its
// base name. "/build" skips the `build` of the root and nothing else, while
// "build" keeps matching the base name at any depth.
func dirSet(values []string) (names, paths map[string]bool) {
	names = map[string]bool{}
	paths = map[string]bool{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if strings.HasPrefix(v, "/") {
			if p := strings.ToLower(strings.Trim(v, "/")); p != "" {
				paths[p] = true
			}
			continue
		}
		names[strings.ToLower(v)] = true
	}
	return names, paths
}

// underRoot expresses a path found while walking under the root the caller
// configured. The walk happens under the resolved root (the symlink is
// followed to enter it), but the path that leaves the package is the one the
// caller knows: `~/Vault/a.md`, not `/mnt/datos/a.md`.
func underRoot(root, rel string) string {
	if rel == "." {
		return root
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

// evalSymlinks is the root resolution WalkChecked uses. It is a variable so
// the test can simulate a root that cannot be resolved.
var evalSymlinks = filepath.EvalSymlinks

// walkDir is the traversal WalkChecked uses. It is a variable so the test can
// make the walk fail and check how that error leaves the package.
var walkDir = filepath.WalkDir

// Skip is one entry the walk could not read.
type Skip struct {
	Path string
	Err  error
}

// WalkResult is the outcome of a walk: the files it found and the entries it
// could not read. A result with skips is partial: the corpus holds more
// files than the ones it lists.
type WalkResult struct {
	Files   []File
	Skipped []Skip
}

// Partial reports whether the walk left part of the tree unread. A file that
// disappeared while it was being read (ENOENT) does not count: it is gone,
// not unreadable, and the prune has to remove it from the index.
func (r WalkResult) Partial() bool {
	for _, s := range r.Skipped {
		if !errors.Is(s.Err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

// firstError returns the error that best explains an empty result: a
// non-ENOENT skip first ("I could not read it"), and only then the ENOENT of
// a file that vanished ("it is not there anymore").
func (r WalkResult) firstError() error {
	var gone error
	for _, s := range r.Skipped {
		if !errors.Is(s.Err, fs.ErrNotExist) {
			return s.Err
		}
		if gone == nil {
			gone = s.Err
		}
	}
	return gone
}

// WalkChecked walks root and reports what it found and what it could not
// read.
//
// The error is reserved for a walk that cannot happen at all (missing root,
// root that is not a directory). An entry that cannot be read is reported in
// the result: the caller has to be able to tell a complete corpus from a
// partial one, because it prunes the index against this list.
func WalkChecked(root string, opts Options) (WalkResult, error) {
	// `File.Path` promises to be absolute, so the root is made absolute
	// before anything else: with a relative root the paths came out relative
	// and the CLI's path filter (which compares against an absolute path)
	// matched nothing.
	root, err := filepath.Abs(root)
	if err != nil {
		return WalkResult{}, fmt.Errorf("vault: %w", err)
	}
	st, err := os.Stat(root)
	if err != nil {
		return WalkResult{}, fmt.Errorf("vault: %w", err)
	}
	if !st.IsDir() {
		return WalkResult{}, errors.New("vault: root is not a directory")
	}
	// WalkDir does not follow symlinks, and the root itself can be one: a vault
	// mounted through a link looked like a single file and the walk returned
	// zero documents without an error. Resolve it first.
	//
	// The resolved root is only used to WALK. The paths that leave this
	// function are expressed under the root the caller configured, so the
	// caller's filters (which compare against the configured path) keep
	// matching.
	walkRoot := root
	resolved, rerr := evalSymlinks(root)
	switch {
	case rerr == nil:
		walkRoot = resolved
	default:
		// The resolution failed. If the root is a symlink, walking it as it
		// is enters nothing: the walk returns zero files with no error,
		// which is the historical HIGH by another door. A plain root is
		// walked as it is.
		if fi, serr := os.Lstat(root); serr == nil && fi.Mode()&fs.ModeSymlink != 0 {
			return WalkResult{}, fmt.Errorf("vault: cannot resolve the root symlink %s: %w", root, rerr)
		}
	}
	include := normalizeList(opts.Include)
	exclude := normalizeList(opts.Exclude)
	skipDirs, skipDirPaths := dirSet(opts.ExcludeDirs)

	var files []File
	var skipped []Skip
	err = walkDir(walkRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// One unreadable entry must not abort the whole walk: the rest of
			// the corpus is still indexable. The error is recorded so the
			// caller can tell "I read everything" from "I read what I could".
			skipped = append(skipped, Skip{Path: path, Err: err})
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != walkRoot {
				if skipDirs[strings.ToLower(d.Name())] {
					return fs.SkipDir
				}
				if len(skipDirPaths) > 0 {
					if rel, rerr := filepath.Rel(walkRoot, path); rerr == nil {
						if skipDirPaths[filepath.ToSlash(rel)] {
							return fs.SkipDir
						}
					}
				}
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		ext := NormalizeExt(filepath.Ext(d.Name()))
		if len(include) > 0 && !include[ext] {
			return nil
		}
		if exclude[ext] {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			// The stat failed: the file is not readable, and the reason has
			// to reach the caller. Silently dropping it left the vault in
			// zero files with no error (a readable-but-not-executable
			// directory is enough to trigger it).
			skipped = append(skipped, Skip{Path: path, Err: ierr})
			return nil
		}
		if opts.MaxSize > 0 && info.Size() > opts.MaxSize {
			return nil
		}
		rel, rerr := filepath.Rel(walkRoot, path)
		if rerr != nil {
			return nil
		}
		files = append(files, File{
			Path:  underRoot(root, rel),
			Rel:   filepath.ToSlash(rel),
			Ext:   ext,
			Size:  info.Size(),
			MTime: info.ModTime().Unix(),
		})
		return nil
	})
	if err != nil {
		// The walk failed as a whole. The error leaves the package with the
		// same prefix as the root error, so a caller can tell "error de
		// vault" from "error de otro lado" by the prefix alone.
		return WalkResult{}, fmt.Errorf("vault: %w", err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Rel < files[j].Rel })
	return WalkResult{Files: files, Skipped: skipped}, nil
}

// Walk returns the files under root that pass the filters, sorted by path.
//
// It is the historical entry point and it cannot tell the caller whether the
// walk was complete: a tree with an unreadable subtree returns the files it
// could read and no error. Callers that compare the list against an index
// (the prune does) must use WalkChecked.
//
// The walk does NOT follow `.gitignore`: the filters are by extension and by
// directory, and a vault is not a git checkout. See README.md.
func Walk(root string, opts Options) ([]File, error) {
	res, err := WalkChecked(root, opts)
	if err != nil {
		return nil, err
	}
	// Zero files with an error is never a valid answer: it is the shape of the
	// silent failures this package keeps producing.
	if len(res.Files) == 0 {
		if ferr := res.firstError(); ferr != nil {
			return nil, fmt.Errorf("vault: %w", ferr)
		}
	}
	return res.Files, nil
}

// ExtNone is the key Summarize uses for the files without an extension. The
// empty string is not a usable label: it showed up as a row with a blank type
// in the CLI summary, indistinguishable from a formatting accident.
const ExtNone = "(sin extensión)"

// Summary aggregates a walk by extension.
type Summary struct {
	Total int
	Bytes int64
	ByExt map[string]ExtStat
}

// ExtStat is the count and size of one extension.
type ExtStat struct {
	Files int
	Bytes int64
}

// Summarize groups files by extension.
func Summarize(files []File) Summary {
	s := Summary{ByExt: map[string]ExtStat{}}
	for _, f := range files {
		key := f.Ext
		if key == "" {
			key = ExtNone
		}
		e := s.ByExt[key]
		e.Files++
		e.Bytes += f.Size
		s.ByExt[key] = e
		s.Total++
		s.Bytes += f.Size
	}
	return s
}

// statFile is the stat `Hash` uses. It is a variable so the test can
// simulate a file that changes while it is being read.
var statFile = os.Stat

// hashState is what `Hash` remembers about the file before reading it.
type hashState struct {
	size    int64
	modTime time.Time
}

// stateOf takes the snapshot of a file that `Hash` compares against.
func stateOf(info os.FileInfo) hashState {
	return hashState{size: info.Size(), modTime: info.ModTime()}
}

// changedSince reports whether the file changed between two snapshots.
func changedSince(before, after hashState) bool {
	return before.size != after.size || !before.modTime.Equal(after.modTime)
}

// Hash returns the sha256 of a file's content.
//
// It verifies before reading: the path has to be a regular file (a directory,
// a device or a fifo describes no content, and opening a fifo blocks
// forever), and it verifies after reading: a file that changed while it was
// read has no hash that describes anything, so it is an error instead of a
// hash of a torn state.
func Hash(path string) (string, error) {
	info, err := statFile(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("vault: %s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	after, err := statFile(path)
	if err != nil {
		return "", err
	}
	if changedSince(stateOf(info), stateOf(after)) {
		return "", fmt.Errorf("vault: %s changed while it was being hashed", path)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
