// Package wiring is the composition root shared by the entry points.
//
// The daemon and the CLI build the same engine, open the same store and read the
// same catalogue; when each one did it by hand they drifted (the daemon ignored
// the user catalogue and Qdrant was opened nine times with nine copies of the
// same host:port parsing). Nothing here is business logic: it only connects the
// pieces the domains define.
package wiring

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"

	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/embed"
	"github.com/Below-Z3R0/argos/internal/models"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/rerank"
	"github.com/Below-Z3R0/argos/internal/runtime"
	"github.com/Below-Z3R0/argos/internal/service"
	qstore "github.com/Below-Z3R0/argos/internal/store/qdrant"
)

// ErrInvalidURL marks a qdrant.url that is not "host:port". Its text is the
// prefix of the messages that carry it: "qdrant.url debe ser host:puerto: …"
// and "qdrant.url: …".
//
// A caller that treats a malformed URL differently from an unreachable Qdrant
// needs to tell them apart, and OpenStore is the only one that knows which is
// which.
var ErrInvalidURL = errors.New("qdrant.url")

// App is everything a long-running entry point needs. Close releases both.
type App struct {
	Engine *service.Engine
	Store  *qstore.Store
}

// OpenStore connects to Qdrant using qdrant.url.
func OpenStore(cfg config.Config) (*qstore.Store, error) {
	host, portStr, err := net.SplitHostPort(cfg.Qdrant.URL)
	if err != nil {
		return nil, fmt.Errorf("%w debe ser host:puerto: %w", ErrInvalidURL, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidURL, err)
	}
	return qstore.NewWithREST(host, port, cfg.Qdrant.RESTURL, cfg.Qdrant.SnapshotsPath)
}

// OpenModels returns the store for installed models under paths.home.
func OpenModels(cfg config.Config) *models.Store {
	return models.New(filepath.Join(cfg.Paths.Home, "models"))
}

// Open builds the catalogue, the store and the engine.
func Open(cfg config.Config) (*App, error) {
	catalog, err := registry.LoadEffective()
	if err != nil {
		return nil, err
	}
	store, err := OpenStore(cfg)
	if err != nil {
		return nil, err
	}
	modelStore := OpenModels(cfg)
	lib := runtime.DiscoverRuntime(cfg.Paths.Home)
	// The arena setting is read when a session is created, not when the
	// daemon starts: changing it applies to the next model load.
	cpuArena := cpuArenaProvider(cfg)

	factories := service.Factories{
		Embedder: func(m registry.Model, dims int) (service.Embedder, error) {
			dir, err := modelStore.Dir(m.Task, m.ID)
			if err != nil {
				return nil, err
			}
			if _, ok := modelStore.Status(m.Task, m.ID); !ok {
				return nil, fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
			}
			return embed.NewORT(embed.ORTOptions{
				ModelPath:     filepath.Join(dir, "model.onnx"),
				TokenizerPath: filepath.Join(dir, "tokenizer.json"),
				LibraryPath:   lib,
				Name:          m.ID,
				Dims:          dims,
				MaxTokens:     m.Specs.MaxTokens,
				Pooling:       m.Specs.Pooling,
				QueryInstruct: m.QueryInstruction,
				Prefixes:      m.Prefixes,
				Threads:       cfg.Resources.Threads,
				BatchSize:     cfg.Resources.Batch,
				Device:        cfg.Resources.Devices.Embed,
				GPUIndex:      -1,
				CPUArena:      cpuArena(),
			})
		},
		Reranker: func(m registry.Model) (service.Reranker, error) {
			dir, err := modelStore.Dir(m.Task, m.ID)
			if err != nil {
				return nil, err
			}
			if _, ok := modelStore.Status(m.Task, m.ID); !ok {
				return nil, fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
			}
			return rerank.New(rerank.Options{
				ModelPath:     filepath.Join(dir, "model.onnx"),
				TokenizerPath: filepath.Join(dir, "tokenizer.json"),
				LibraryPath:   lib,
				Device:        cfg.Resources.Devices.Rerank,
				GPUIndex:      -1,
				Threads:       cfg.Resources.Threads,
				Format:        m.RerankFormat,
				Instruction:   m.QueryInstruction,
			})
		},
	}

	return &App{Engine: service.New(cfg, catalog, store, factories), Store: store}, nil
}

// Close releases the engine's models and the Qdrant connection.
func (a *App) Close() error {
	if a == nil {
		return nil
	}
	a.Engine.Close()
	return a.Store.Close()
}

// cpuArenaProvider returns the arena setting of the config file at call time.
// A missing or broken file keeps the last good value: a bad YAML must not take
// the daemon down when the next model loads.
func cpuArenaProvider(cfg config.Config) func() bool {
	last := cfg.Resources.CpuArena
	return func() bool {
		path, err := config.FilePath()
		if err != nil {
			return last
		}
		fresh, err := config.Load(path)
		if err != nil {
			return last
		}
		last = fresh.Resources.CpuArena
		return last
	}
}
