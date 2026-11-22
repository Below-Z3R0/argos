package ingest

import (
	"context"

	"github.com/Below-Z3R0/argos/internal/chunk"
	"github.com/Below-Z3R0/argos/internal/manifest"
	"github.com/Below-Z3R0/argos/internal/parse"
	"github.com/Below-Z3R0/argos/internal/vault"
)

// RunWalk indexes the result of a vault walk.
//
// A walk that could not read part of the tree returns a partial list:
// everything missing from it is still on disk. The prune compares the
// manifest against that list and deletes what is not in it, so a partial walk
// would erase documents that exist (the same precaution as Options.Partial).
//
// `Run` is the historical entry point: it takes a plain list and takes it as
// the whole corpus.
func RunWalk(
	ctx context.Context,
	res vault.WalkResult,
	reg *parse.Registry,
	splitter chunk.Splitter,
	emb Embedder,
	store Store,
	man *manifest.Manifest,
	opts Options,
) (Stats, error) {
	if res.Partial() {
		opts.Partial = true
	}
	return Run(ctx, res.Files, reg, splitter, emb, store, man, opts)
}
