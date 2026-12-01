// Command argosd is the long-running Argos service.
//
// It keeps the embedding and reranking models loaded and serves search over
// HTTP. The CLI stays for administration; this is what makes repeated search
// calls cost milliseconds instead of reloading a model each time.
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Below-Z3R0/argos/internal/api"
	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/runtime"
	"github.com/Below-Z3R0/argos/internal/wiring"
)

func main() {
	addr := flagValue("addr", "127.0.0.1:7712", "dirección de escucha")
	preload := flagValue("preload", "none", "carga modelos al arrancar: none|embed|rerank|all")
	if addr == "" {
		return
	}
	cfgPath, err := config.FilePath()
	if err != nil {
		log.Fatalf("argosd: %v", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Fatalf("argosd: %v", err)
	}
	app, err := wiring.Open(cfg)
	if err != nil {
		log.Fatalf("argosd: %v", err)
	}
	defer app.Close()
	engine := app.Engine

	if preload != "" && preload != "none" {
		start := time.Now()
		var err error
		switch preload {
		case "embed", "rerank", "all":
			err = engine.Load(context.Background(), preload)
		default:
			err = engine.LoadModel(context.Background(), preload)
		}
		if err != nil {
			log.Printf("argosd: preload %s falló: %v", preload, err)
		} else {
			log.Printf("argosd: preload %s en %d ms", preload, time.Since(start).Milliseconds())
		}
	}

	server := &http.Server{
		Addr:              addr,
		Handler:           api.New(engine).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Load can take 5 minutes and search 2; keep the writer above both.
		WriteTimeout: 10 * time.Minute,
		IdleTimeout:  2 * time.Minute,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		log.Printf("argosd %s escuchando en http://%s (colección %s)", runtime.String(), addr, cfg.Index.Collection)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("argosd: %v", err)
		}
	}()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
}

// flagValue is a tiny wrapper so main stays readable.
func flagValue(name, def, usage string) string {
	value := def
	for i, a := range os.Args[1:] {
		if a == "--"+name && i+2 <= len(os.Args)-1 {
			value = os.Args[i+2]
		}
		if a == "--help" || a == "-h" {
			fmt.Printf("argosd — servicio de búsqueda de Argos\n\n  --%s string\n    %s (default %q)\n", name, usage, def)
			return ""
		}
	}
	return value
}
