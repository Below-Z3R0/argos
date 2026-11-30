// Package ingest turns files into points: parse, chunk, embed, upsert, commit.
//
// It is the only package that knows the order of the pipeline. The rest are
// independent pieces with narrow contracts, which is what makes the diff logic
// testable without a model or a vector database.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Below-Z3R0/argos/internal/chunk"
	"github.com/Below-Z3R0/argos/internal/manifest"
	"github.com/Below-Z3R0/argos/internal/parse"
	"github.com/Below-Z3R0/argos/internal/parse/layout"
	"github.com/Below-Z3R0/argos/internal/runtime"
	"github.com/Below-Z3R0/argos/internal/sparse"
	"github.com/Below-Z3R0/argos/internal/vault"
)

// Embedder is the subset of the embedding model the pipeline needs.
type Embedder interface {
	Name() string
	Dim() int
	EmbedPassages(ctx context.Context, texts []string) ([][]float32, error)
}

// Store is the subset of Qdrant the pipeline needs.
type Store interface {
	EnsureCollection(ctx context.Context, name string, dim int, quantization string) (created bool, err error)
	EnsurePayloadIndexes(ctx context.Context, name string) error
	UpsertWithWait(ctx context.Context, collection string, points []runtime.Point, wait bool) error
	DeleteByIDs(ctx context.Context, collection string, ids []string) error
	DeleteByPayload(ctx context.Context, collection, field, value string) error
	SetPayload(ctx context.Context, collection string, id string, payload map[string]any) error
}

// Options configures one run.
type Options struct {
	Collection   string
	Model        string
	Quantization string
	BatchSize    int    // points per upsert
	DryRun       bool   // compute the plan without touching the store
	Full         bool   // ignore the manifest and re-embed everything
	LayoutURL    string // docling-serve, empty disables it
	LayoutMode   string // auto | always | never
	Progress     func(Event)

	// Dims is the width of the collection the run writes to. Zero means
	// "unknown": the check against the embedder is skipped.
	Dims int

	// Partial marks a list that is not the whole corpus (--path, --limit or
	// custom filters). The prune is skipped: anything absent from a partial
	// list is still on disk.
	Partial bool

	// PauseAtPct stops the admission of files when the resident memory of
	// the process passes this percentage of the total RAM. Zero disables
	// the guardian.
	PauseAtPct int

	// RSSMB and TotalRAMMB are the gauges of the guardian. A nil gauge
	// means the real implementation, which reads /proc.
	RSSMB      func() (int, error)
	TotalRAMMB func() (int, error)

	// Sleep is how the guardian waits between two measurements. Nil means
	// time.Sleep.
	Sleep func(time.Duration)

	// Log is where the guardian writes its warnings. Nil means stderr.
	Log io.Writer
}

// Event is one progress notification.
type Event struct {
	Rel     string
	Action  string // added, updated, deleted, skipped
	Chunks  int
	Embed   int
	Reused  int
	Current int
	Total   int
}

// Stats summarizes a run.
type Stats struct {
	Scanned int
	Skipped int
	Added   int
	Updated int
	Removed int
	Chunks  int
	Embed   int
	Reused  int
	Errors  []string
}

// Run indexes the files, updating only what changed.
func Run(
	ctx context.Context,
	files []vault.File,
	reg *parse.Registry,
	splitter chunk.Splitter,
	emb Embedder,
	store Store,
	man *manifest.Manifest,
	opts Options,
) (Stats, error) {
	// The collection of a base has a fixed width: a vector of another size
	// is rejected by Qdrant, or worse, stored where nothing can find it.
	// The check is before the store is touched.
	if opts.Dims > 0 && emb.Dim() != opts.Dims {
		return Stats{}, fmt.Errorf("ingest: la base espera %d dims y el modelo %s produce %d", opts.Dims, emb.Name(), emb.Dim())
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 128
	}
	var stats Stats
	stats.Scanned = len(files)

	if !opts.DryRun {
		// EnsureCollection reports whether it created the collection. Creating the
		// payload indexes is only needed for a new collection: doing it on every
		// index means five repeated Qdrant calls that return "already exists".
		created, err := store.EnsureCollection(ctx, opts.Collection, emb.Dim(), opts.Quantization)
		if err != nil {
			return stats, err
		}
		if created {
			if err := store.EnsurePayloadIndexes(ctx, opts.Collection); err != nil {
				return stats, err
			}
		}
	}

	present := make(map[string]bool, len(files))
	guard := newGuardian(opts)
	for i, file := range files {
		present[file.Rel] = true
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		// The guardian measures before each file, never in the middle of
		// one: it stops the admission of the next file, it does not kill
		// the one that is already being embedded.
		if err := guard.admit(len(files) - i); err != nil {
			return stats, err
		}
		action, n, embedded, reused, err := indexFile(ctx, file, reg, splitter, emb, store, man, opts)
		if err != nil {
			stats.Errors = append(stats.Errors, fmt.Sprintf("%s: %v", file.Rel, err))
			continue
		}
		stats.Chunks += n
		stats.Embed += embedded
		stats.Reused += reused
		switch action {
		case "added":
			stats.Added++
		case "updated":
			stats.Updated++
		default:
			stats.Skipped++
		}
		if opts.Progress != nil {
			opts.Progress(Event{Rel: file.Rel, Action: action, Chunks: n, Embed: embedded, Reused: reused, Current: i + 1, Total: len(files)})
		}
	}

	// The prune compares the manifest against the list it received, so it is
	// only valid when that list is the whole corpus. A partial run (--path,
	// --limit, custom filters) gets a subset: everything missing from it is
	// still on disk and must stay in the index.
	if !opts.Partial {
		removed, err := prune(ctx, present, store, man, opts)
		if err != nil {
			return stats, err
		}
		stats.Removed = removed
	}
	return stats, nil
}

func indexFile(
	ctx context.Context,
	file vault.File,
	reg *parse.Registry,
	splitter chunk.Splitter,
	emb Embedder,
	store Store,
	man *manifest.Manifest,
	opts Options,
) (action string, chunks, embedded, reused int, err error) {
	prev, known, err := man.Get(file.Rel)
	if err != nil {
		return "", 0, 0, 0, err
	}
	// The content hash is the only skip criterion. mtime+size do not
	// determine the content: `rsync -a`, `cp -p` and `tar -x` restore the
	// mtime, and the mtime of the vault has a one-second resolution, so a
	// file that changed while keeping both was skipped forever (BUG-16).
	hash, err := vault.Hash(file.Path)
	if err != nil {
		return "", 0, 0, 0, err
	}
	if !opts.Full && known && prev.Hash == hash && prev.Model == opts.Model {
		return "skipped", 0, 0, 0, nil
	}

	if _, ok := reg.Lookup(file.Path); !ok {
		return "skipped", 0, 0, 0, nil
	}
	doc, err := reg.Parse(ctx, file.Path, file.Rel)
	if err != nil {
		return "", 0, 0, 0, err
	}
	if opts.LayoutURL != "" && activeLayout(opts.LayoutMode, doc) {
		if converted, cerr := layout.New(opts.LayoutURL).Convert(ctx, file.Path); cerr == nil {
			if parsed, perr := parse.MarkdownString(converted, file.Rel); perr == nil {
				doc = parsed
			}
		}
	}
	chunksList := splitter.Split(doc)
	if len(chunksList) == 0 {
		// The file lost its content: the points of the previous run are
		// deleted below, so the run has to say "updated" and not "skipped"
		// (BUG-15). A file that never had chunks did not change anything and
		// stays "skipped".
		action := "skipped"
		if len(prev.Chunks) > 0 {
			action = "updated"
		}
		// Record the file so the next run skips it instead of parsing it again.
		if !opts.DryRun {
			// The file used to have chunks: their ids are the only handle to the
			// points, so delete them before the Put forgets the list.
			if len(prev.Chunks) > 0 {
				ids := make([]string, 0, len(prev.Chunks))
				for _, c := range prev.Chunks {
					ids = append(ids, c.ID)
				}
				if err := store.DeleteByIDs(ctx, opts.Collection, ids); err != nil {
					return "", 0, 0, 0, err
				}
			}
			// The Put is the last write of the file: if it fails, the store and
			// the manifest disagree and nobody says so. Report it like every
			// other manifest write of this module.
			if err := man.Put(manifest.FileState{Rel: file.Rel, Hash: hash, MTime: file.MTime, Size: file.Size, Model: opts.Model, Indexed: time.Now().UTC()}); err != nil {
				return "", 0, 0, 0, err
			}
		}
		return action, 0, 0, 0, nil
	}

	desired := make(map[string]bool, len(chunksList))
	for _, c := range chunksList {
		desired[c.ID] = true
	}
	previous := make(map[string]bool, len(prev.Chunks))
	var stale []string
	for _, c := range prev.Chunks {
		previous[c.ID] = true
		if !desired[c.ID] {
			stale = append(stale, c.ID)
		}
	}

	// A full reindex re-embeds everything but keeps the previous manifest for
	// one reason: its ids are the only way to delete old chunks safely. The
	// delete happens after the upsert (see below), never before.
	// A chunk can only be reused if the model did not change: the chunk id
	// depends on the content, not on the model, so the same id with a new
	// model means the stored vector belongs to the old model (BUG-6).
	sameModel := prev.Model == opts.Model
	var toEmbed []chunk.Chunk
	var reusedChunks []chunk.Chunk
	for _, c := range chunksList {
		if previous[c.ID] && !opts.Full && sameModel {
			reused++
			reusedChunks = append(reusedChunks, c)
			continue
		}
		toEmbed = append(toEmbed, c)
	}

	if opts.DryRun {
		return actionFor(known), len(chunksList), len(toEmbed), reused, nil
	}

	var written []runtime.Point
	if len(toEmbed) > 0 {
		vecs, err := emb.EmbedPassages(ctx, textsOf(toEmbed))
		if err != nil {
			return "", 0, 0, 0, nameChunk(err, toEmbed)
		}
		if len(vecs) != len(toEmbed) {
			return "", 0, 0, 0, fmt.Errorf("embedder returned %d vectors for %d chunks", len(vecs), len(toEmbed))
		}
		points := make([]runtime.Point, len(toEmbed))
		written = points
		for i, c := range toEmbed {
			sv := sparse.Encode(c.Text)
			points[i] = runtime.Point{
				ID:            c.ID,
				Vector:        vecs[i],
				SparseIndices: sv.Indices,
				SparseValues:  sv.Values,
				Payload:       payloadFor(file, doc, c, hash),
			}
		}
		if err := upsertBatches(ctx, store, opts.Collection, points, opts.BatchSize); err != nil {
			// A batched upsert can die halfway: the batches that went through
			// already wrote points. Those ids are in no manifest entry, so the
			// prune can never delete them and the content of the file would
			// outlive it (BUG-8). Roll them back.
			if rbErr := rollbackUntracked(ctx, store, opts.Collection, written, prev); rbErr != nil {
				return "", 0, 0, 0, fmt.Errorf("%w (rollback: %v)", err, rbErr)
			}
			return "", 0, 0, 0, err
		}
		embedded = len(toEmbed)
	}

	// A reused chunk keeps its vector but not its metadata: the tags, the
	// mtime and the file hash of the file can change without the text of the
	// chunk changing, and the chunk index moves when a section is inserted
	// before it. The payload is rewritten whole, so a tag that was removed
	// from the frontmatter disappears from the index too (BUG-13).
	for _, c := range reusedChunks {
		if err := store.SetPayload(ctx, opts.Collection, c.ID, payloadFor(file, doc, c, hash)); err != nil {
			// The upsert already wrote the new points and no manifest entry
			// knows their ids: the prune can never delete them, so the
			// content of the file would outlive it (BUG-8). Roll them back.
			if rbErr := rollbackUntracked(ctx, store, opts.Collection, written, prev); rbErr != nil {
				return "", 0, 0, 0, fmt.Errorf("%w (rollback: %v)", err, rbErr)
			}
			return "", 0, 0, 0, err
		}
	}

	// Delete stale points only after the new ones are in. If the delete came
	// first and the upsert failed, the file would lose its content entirely.
	if len(stale) > 0 {
		if err := store.DeleteByIDs(ctx, opts.Collection, stale); err != nil {
			// The upsert already wrote the new points and no manifest entry
			// knows their ids: the prune can never delete them, so the
			// content of the file would outlive it (BUG-11). Roll them back
			// and leave the store as it was.
			if rbErr := rollbackUntracked(ctx, store, opts.Collection, written, prev); rbErr != nil {
				return "", 0, 0, 0, fmt.Errorf("%w (rollback: %v)", err, rbErr)
			}
			return "", 0, 0, 0, err
		}
	}

	refs := make([]manifest.ChunkRef, len(chunksList))
	for i, c := range chunksList {
		refs[i] = manifest.ChunkRef{ID: c.ID, Hash: c.Hash}
	}
	state := manifest.FileState{
		Rel:     file.Rel,
		Hash:    hash,
		MTime:   file.MTime,
		Size:    file.Size,
		Model:   opts.Model,
		Chunks:  refs,
		Indexed: time.Now().UTC(),
	}
	if err := man.Put(state); err != nil {
		// The points are in the store but no manifest entry knows their ids:
		// the prune can never delete them, so the content of the file would
		// outlive the file (BUG-10). Roll them back.
		if rbErr := rollbackUntracked(ctx, store, opts.Collection, written, prev); rbErr != nil {
			return "", 0, 0, 0, fmt.Errorf("%w (rollback: %v)", err, rbErr)
		}
		return "", 0, 0, 0, err
	}
	return actionFor(known), len(chunksList), embedded, reused, nil
}

// rollbackUntracked deletes the points of a failed file that no manifest
// entry knows about.
//
// The manifest lists the chunk ids of the last successful index of a file. A
// batched upsert that dies halfway leaves points whose ids are in no entry:
// the prune deletes by the ids of the manifest, so those points would survive
// the file that produced them and its content would stay searchable after the
// file left the vault.
//
// The ids the manifest already knows are left alone: they are the points of
// the previous version of the file, and the manifest still describes them.
func rollbackUntracked(ctx context.Context, store Store, collection string, points []runtime.Point, prev manifest.FileState) error {
	if len(points) == 0 {
		return nil
	}
	known := make(map[string]bool, len(prev.Chunks))
	for _, c := range prev.Chunks {
		known[c.ID] = true
	}
	ids := make([]string, 0, len(points))
	for _, p := range points {
		if !known[p.ID] {
			ids = append(ids, p.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return store.DeleteByIDs(ctx, collection, ids)
}

func upsertBatches(ctx context.Context, store Store, collection string, points []runtime.Point, size int) error {
	for start := 0; start < len(points); start += size {
		end := start + size
		if end > len(points) {
			end = len(points)
		}
		wait := end == len(points) // wait once, at the end
		if err := store.UpsertWithWait(ctx, collection, points[start:end], wait); err != nil {
			return err
		}
	}
	return nil
}

// payloadFor builds the payload of a chunk: the data of the chunk itself
// plus the data of the file it belongs to.
//
// It is the same payload for a chunk that is embedded and for one that is
// reused: the reused one keeps its vector but gets the current metadata
// (BUG-13).
func payloadFor(file vault.File, doc parse.Document, c chunk.Chunk, hash string) map[string]any {
	p := map[string]any{
		"path":         file.Rel,
		"dirs":         parentDirs(file.Rel),
		"heading":      c.Heading,
		"chunk_index":  c.Index,
		"content_hash": c.Hash,
		"file_hash":    hash,
		"mtime":        file.MTime,
		"tokens":       c.Tokens,
		"text":         c.Text,
		"tags":         doc.Tags,
		"lang":         doc.Lang,
	}
	// The frontmatter dates travel with the document: they were parsed and
	// thrown away until now.
	if v := doc.Meta["created"]; v != "" {
		p["created"] = v
	}
	if v := doc.Meta["updated"]; v != "" {
		p["updated"] = v
	}
	return p
}

// parentDirs lists every ancestor folder of a relative path. Storing them in
// the payload lets a search restrict itself to a subtree with one keyword
// match: "work" matches work/a/b.md, and "learning/projects" matches anything
// below that folder.
func parentDirs(rel string) []string {
	dir := path.Dir(filepath.ToSlash(rel))
	if dir == "." || dir == "/" {
		return nil
	}
	parts := strings.Split(strings.Trim(dir, "/"), "/")
	out := make([]string, 0, len(parts))
	for i := range parts {
		out = append(out, strings.Join(parts[:i+1], "/"))
	}
	return out
}

// prune removes points of files that no longer exist on disk.
func prune(ctx context.Context, present map[string]bool, store Store, man *manifest.Manifest, opts Options) (int, error) {
	all, err := man.All()
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, st := range all {
		if present[st.Rel] {
			continue
		}
		if !opts.DryRun {
			// Delete by chunk id, not by file_hash: the hash is the content, so
			// a rename or a duplicate shares it with the file that just got
			// written and the payload delete would take those points too.
			ids := make([]string, 0, len(st.Chunks))
			for _, c := range st.Chunks {
				ids = append(ids, c.ID)
			}
			var err error
			if len(ids) > 0 {
				err = store.DeleteByIDs(ctx, opts.Collection, ids)
			} else {
				// Entries written before the ids were kept have no other handle:
				// their points are found by path. By content hash would be
				// wrong: the hash is the content, so a sibling with the same
				// content would lose its points too (BUG-8).
				err = store.DeleteByPayload(ctx, opts.Collection, "path", st.Rel)
			}
			if err != nil {
				return removed, err
			}
			if err := man.Delete(st.Rel); err != nil {
				return removed, err
			}
		}
		removed++
	}
	return removed, nil
}

// activeLayout decides whether a document goes through Docling. A PDF without
// a text layer always does: indexing an empty chunk is worse than paying the
// extra seconds.
func activeLayout(mode string, doc parse.Document) bool {
	switch mode {
	case "never":
		return false
	case "always":
		return true
	default:
		return doc.Meta["needs_ocr"] == "true"
	}
}

func actionFor(known bool) string {
	if known {
		return "updated"
	}
	return "added"
}

func textsOf(chunks []chunk.Chunk) []string {
	out := make([]string, len(chunks))
	for i, c := range chunks {
		out[i] = c.Text
	}
	return out
}

// overLimitError is the error an embedder returns when an input does not
// fit the model's token limit. It exposes the position of the offending
// input so this package can say which chunk it was.
//
// It is an interface and not a concrete type so that ingest keeps its
// narrow contract with the embedder: the pipeline only needs to know that
// some embedder refused a passage and which one.
type overLimitError interface {
	error
	OverLimitIndex() int
}

// nameChunk adds the chunk identity to the refusal of the embedder.
//
// The embedder knows how many tokens the passage had and what the model's
// limit is, but not which chunk of which file it was: that is the
// pipeline's business. Without it the operator gets a number and no place
// to look.
func nameChunk(err error, chunks []chunk.Chunk) error {
	var over overLimitError
	if !errors.As(err, &over) {
		return err
	}
	i := over.OverLimitIndex()
	if i < 0 || i >= len(chunks) {
		return err
	}
	c := chunks[i]
	return fmt.Errorf("chunk %d (%s): %w", c.Index, c.Heading, err)
}
