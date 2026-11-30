package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/db"
)

// configPath is where the isolated home keeps its configuration.
func configPath(t *testing.T, home string) string {
	t.Helper()
	return filepath.Join(home, "config.yaml")
}

// writeConfigFile writes a configuration document by hand, so the tests can
// start from a file that is not the one `config set` would write.
func writeConfigFile(t *testing.T, home, body string) {
	t.Helper()
	path := configPath(t, home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// --- getKey / setKey (funciones puras) -------------------------------------

func TestGetKeyReadsEveryDocumentedKey(t *testing.T) {
	home := newHome(t)
	cfg := testConfig(t, home)
	cfg.Filters.Include = []string{".md", ".txt"}
	cfg.Filters.Exclude = []string{"privado"}
	cfg.Filters.ExcludeDirs = []string{".git", ".obsidian"}
	cfg.Search.Hybrid = false

	cases := []struct {
		key  string
		want string
	}{
		{"paths.home", cfg.Paths.Home},
		{"paths.vault", cfg.Paths.Vault},
		{"paths.compose", cfg.Paths.Compose},
		{"defaults.embedding", cfg.Defaults.Embedding},
		{"defaults.reranker", cfg.Defaults.Reranker},
		{"filters.include", ".md,.txt"},
		{"filters.exclude", "privado"},
		{"filters.exclude_dirs", ".git,.obsidian"},
		{"chunking.max_tokens", "800"},
		{"chunking.min_tokens", "500"},
		{"chunking.overlap", "120"},
		{"resources.mode", cfg.Resources.Mode},
		{"resources.devices.embed", cfg.Resources.Devices.Embed},
		{"resources.devices.rerank", cfg.Resources.Devices.Rerank},
		{"resources.threads", "0"},
		{"resources.batch", "1"},
		{"resources.cpu_arena", "false"},
		{"qdrant.url", cfg.Qdrant.URL},
		{"qdrant.rest_url", cfg.Qdrant.RESTURL},
		{"qdrant.snapshots_path", cfg.Qdrant.SnapshotsPath},
		{"search.hybrid", "false"},
		{"service.url", cfg.Service.URL},
		{"index.collection", cfg.Index.Collection},
		{"index.dims", "0"},
		{"index.quantization", cfg.Index.Quantization},
		{"index.upsert_batch", "64"},
		{"layout.url", cfg.Layout.URL},
		{"layout.mode", cfg.Layout.Mode},
	}
	for _, c := range cases {
		got, err := getKey(cfg, c.key)
		if err != nil {
			t.Fatalf("get %s: %v", c.key, err)
		}
		if got != c.want {
			t.Fatalf("get %s = %q, se esperaba %q", c.key, got, c.want)
		}
	}
}

func TestGetKeyRejectsAnUnknownKey(t *testing.T) {
	home := newHome(t)
	cfg := testConfig(t, home)

	if _, err := getKey(cfg, "no.existe"); !errors.Is(err, errUsage) {
		t.Fatalf("get de una clave desconocida: se esperaba un error de uso, vino %v", err)
	}
}

func TestSetKeyWritesEveryDocumentedKey(t *testing.T) {
	home := newHome(t)
	base := testConfig(t, home)

	cases := []struct {
		key   string
		value string
		check func(t *testing.T, cfg config.Config)
	}{
		{"paths.home", "/srv/argos", func(t *testing.T, c config.Config) {
			if c.Paths.Home != "/srv/argos" {
				t.Fatalf("paths.home = %q", c.Paths.Home)
			}
		}},
		{"paths.vault", "/srv/vault", func(t *testing.T, c config.Config) {
			if c.Paths.Vault != "/srv/vault" {
				t.Fatalf("paths.vault = %q", c.Paths.Vault)
			}
		}},
		{"paths.compose", "/srv/compose", func(t *testing.T, c config.Config) {
			if c.Paths.Compose != "/srv/compose" {
				t.Fatalf("paths.compose = %q", c.Paths.Compose)
			}
		}},
		{"defaults.embedding", "e5-base", func(t *testing.T, c config.Config) {
			if c.Defaults.Embedding != "e5-base" {
				t.Fatalf("defaults.embedding = %q", c.Defaults.Embedding)
			}
		}},
		{"defaults.reranker", "qwen3-reranker-0.6b", func(t *testing.T, c config.Config) {
			if c.Defaults.Reranker != "qwen3-reranker-0.6b" {
				t.Fatalf("defaults.reranker = %q", c.Defaults.Reranker)
			}
		}},
		{"filters.include", ".md, .txt", func(t *testing.T, c config.Config) {
			if len(c.Filters.Include) != 2 || c.Filters.Include[0] != ".md" || c.Filters.Include[1] != ".txt" {
				t.Fatalf("filters.include = %v", c.Filters.Include)
			}
		}},
		{"filters.exclude", "secreto,", func(t *testing.T, c config.Config) {
			if len(c.Filters.Exclude) != 1 || c.Filters.Exclude[0] != "secreto" {
				t.Fatalf("filters.exclude = %v", c.Filters.Exclude)
			}
		}},
		{"filters.exclude_dirs", ".git", func(t *testing.T, c config.Config) {
			if len(c.Filters.ExcludeDirs) != 1 || c.Filters.ExcludeDirs[0] != ".git" {
				t.Fatalf("filters.exclude_dirs = %v", c.Filters.ExcludeDirs)
			}
		}},
		{"chunking.max_tokens", "600", func(t *testing.T, c config.Config) {
			if c.Chunking.MaxTokens != 600 {
				t.Fatalf("chunking.max_tokens = %d", c.Chunking.MaxTokens)
			}
		}},
		{"chunking.min_tokens", "100", func(t *testing.T, c config.Config) {
			if c.Chunking.MinTokens != 100 {
				t.Fatalf("chunking.min_tokens = %d", c.Chunking.MinTokens)
			}
		}},
		{"chunking.overlap", "50", func(t *testing.T, c config.Config) {
			if c.Chunking.Overlap != 50 {
				t.Fatalf("chunking.overlap = %d", c.Chunking.Overlap)
			}
		}},
		{"resources.mode", "cpu", func(t *testing.T, c config.Config) {
			if c.Resources.Mode != "cpu" {
				t.Fatalf("resources.mode = %q", c.Resources.Mode)
			}
		}},
		{"resources.devices.embed", "cpu", func(t *testing.T, c config.Config) {
			if c.Resources.Devices.Embed != "cpu" {
				t.Fatalf("resources.devices.embed = %q", c.Resources.Devices.Embed)
			}
		}},
		{"resources.devices.rerank", "gpu", func(t *testing.T, c config.Config) {
			if c.Resources.Devices.Rerank != "gpu" {
				t.Fatalf("resources.devices.rerank = %q", c.Resources.Devices.Rerank)
			}
		}},
		{"resources.threads", "4", func(t *testing.T, c config.Config) {
			if c.Resources.Threads != 4 {
				t.Fatalf("resources.threads = %d", c.Resources.Threads)
			}
		}},
		{"resources.batch", "8", func(t *testing.T, c config.Config) {
			if c.Resources.Batch != 8 {
				t.Fatalf("resources.batch = %d", c.Resources.Batch)
			}
		}},
		{"resources.cpu_arena", "true", func(t *testing.T, c config.Config) {
			if !c.Resources.CpuArena {
				t.Fatal("resources.cpu_arena = false, want true")
			}
		}},
		{"service.url", "http://127.0.0.1:9999", func(t *testing.T, c config.Config) {
			if c.Service.URL != "http://127.0.0.1:9999" {
				t.Fatalf("service.url = %q", c.Service.URL)
			}
		}},
		{"qdrant.url", "127.0.0.1:6334", func(t *testing.T, c config.Config) {
			if c.Qdrant.URL != "127.0.0.1:6334" {
				t.Fatalf("qdrant.url = %q", c.Qdrant.URL)
			}
		}},
		{"qdrant.rest_url", "http://127.0.0.1:6333/", func(t *testing.T, c config.Config) {
			// La barra final se quita: el store la añade al armar la URL.
			if c.Qdrant.RESTURL != "http://127.0.0.1:6333" {
				t.Fatalf("qdrant.rest_url = %q", c.Qdrant.RESTURL)
			}
		}},
		{"qdrant.snapshots_path", "/snapshots", func(t *testing.T, c config.Config) {
			if c.Qdrant.SnapshotsPath != "/snapshots" {
				t.Fatalf("qdrant.snapshots_path = %q", c.Qdrant.SnapshotsPath)
			}
		}},
		{"search.hybrid", "false", func(t *testing.T, c config.Config) {
			if c.Search.Hybrid {
				t.Fatal("search.hybrid sigue en true")
			}
		}},
		{"index.collection", "otra", func(t *testing.T, c config.Config) {
			if c.Index.Collection != "otra" {
				t.Fatalf("index.collection = %q", c.Index.Collection)
			}
		}},
		{"index.dims", "512", func(t *testing.T, c config.Config) {
			if c.Index.Dims != 512 {
				t.Fatalf("index.dims = %d", c.Index.Dims)
			}
		}},
		{"index.quantization", "none", func(t *testing.T, c config.Config) {
			if c.Index.Quantization != "none" {
				t.Fatalf("index.quantization = %q", c.Index.Quantization)
			}
		}},
		{"index.upsert_batch", "32", func(t *testing.T, c config.Config) {
			if c.Index.UpsertBatch != 32 {
				t.Fatalf("index.upsert_batch = %d", c.Index.UpsertBatch)
			}
		}},
		{"layout.url", "http://127.0.0.1:5002", func(t *testing.T, c config.Config) {
			if c.Layout.URL != "http://127.0.0.1:5002" {
				t.Fatalf("layout.url = %q", c.Layout.URL)
			}
		}},
		{"layout.mode", "never", func(t *testing.T, c config.Config) {
			if c.Layout.Mode != "never" {
				t.Fatalf("layout.mode = %q", c.Layout.Mode)
			}
		}},
	}

	for _, c := range cases {
		cfg := base
		if err := setKey(&cfg, c.key, c.value); err != nil {
			t.Fatalf("set %s=%s: %v", c.key, c.value, err)
		}
		c.check(t, cfg)
	}
}

func TestSetKeyTreatsAutoAsTheModelDefault(t *testing.T) {
	home := newHome(t)
	cfg := testConfig(t, home)

	// "auto" es el valor que el catálogo usa cuando el usuario no quiere
	// fijar un tamaño de vector.
	if err := setKey(&cfg, "index.dims", "auto"); err != nil {
		t.Fatalf("set index.dims=auto: %v", err)
	}
	if cfg.Index.Dims != 0 {
		t.Fatalf("index.dims = %d, se esperaba 0 (el default del modelo)", cfg.Index.Dims)
	}
}

func TestSetKeyRejectsWhatCannotBeParsed(t *testing.T) {
	home := newHome(t)
	base := testConfig(t, home)

	cases := []struct {
		key   string
		value string
		want  string
	}{
		{"chunking.max_tokens", "muchos", "debe ser un número"},
		{"chunking.min_tokens", "muchos", "debe ser un número"},
		{"chunking.overlap", "muchos", "debe ser un número"},
		{"resources.threads", "muchos", "debe ser un número"},
		{"resources.batch", "muchos", "debe ser un número"},
		{"resources.cpu_arena", "tal vez", "true o false"},
		{"search.hybrid", "tal vez", "true o false"},
		{"index.dims", "muchos", "número o auto"},
		{"index.upsert_batch", "muchos", "un número"},
		{"index.upsert_batch", "0", "mayor que 0"},
		{"index.upsert_batch", "-8", "mayor que 0"},
	}
	for _, c := range cases {
		cfg := base
		err := setKey(&cfg, c.key, c.value)
		if err == nil {
			t.Fatalf("set %s=%s tuvo que fallar", c.key, c.value)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Fatalf("set %s=%s: se esperaba %q, vino %v", c.key, c.value, c.want, err)
		}
	}
}

func TestSetKeyRejectsAnUnknownKey(t *testing.T) {
	home := newHome(t)
	cfg := testConfig(t, home)

	if err := setKey(&cfg, "no.existe", "x"); !errors.Is(err, errUsage) {
		t.Fatalf("set de una clave desconocida: se esperaba un error de uso, vino %v", err)
	}
}

func TestSetKeyRejectsAValueThatDoesNotValidate(t *testing.T) {
	home := newHome(t)
	base := testConfig(t, home)

	// El valor se escribe pero la config tiene que seguir siendo válida:
	// un paths.home relativo rompe todo lo que depende de él.
	cases := []struct {
		key   string
		value string
	}{
		{"paths.home", "relativo/home"},
		{"paths.vault", "relativo/vault"},
		{"paths.compose", "relativo/compose"},
		{"resources.mode", "turbo"},
		{"index.dims", "99999"},
		{"index.quantization", "int4"},
		{"layout.mode", "tal vez"},
		{"resources.devices.embed", "gpu0"},
	}
	for _, c := range cases {
		cfg := base
		if err := setKey(&cfg, c.key, c.value); err == nil {
			t.Fatalf("set %s=%s tuvo que fallar la validación", c.key, c.value)
		}
	}
}

// --- cmdConfig --------------------------------------------------------------

func TestConfigWithoutArgumentsIsAUsageError(t *testing.T) {
	newHome(t)

	if err := cmdConfig(nil); !errors.Is(err, errUsage) {
		t.Fatalf("config sin argumentos: se esperaba un error de uso, vino %v", err)
	}
}

func TestConfigWithAnUnknownSubcommandIsAUsageError(t *testing.T) {
	newHome(t)

	if err := cmdConfig([]string{"inventado"}); !errors.Is(err, errUsage) {
		t.Fatalf("config inventado: se esperaba un error de uso, vino %v", err)
	}
}

func TestConfigPathPrintsThePathOfTheConfiguration(t *testing.T) {
	home := newHome(t)

	out, _ := captureOutput(t, func() {
		if err := cmdConfig([]string{"path"}); err != nil {
			t.Fatalf("config path: %v", err)
		}
	})
	if strings.TrimSpace(out) != configPath(t, home) {
		t.Fatalf("config path = %q, se esperaba %q", strings.TrimSpace(out), configPath(t, home))
	}
}

func TestConfigListPrintsTheWholeConfiguration(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := cmdConfig([]string{"list"}); err != nil {
			t.Fatalf("config list: %v", err)
		}
	})
	for _, want := range []string{"paths:", "defaults:", "chunking:", "qdrant:", "index:", "resources:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("config list no menciona %q:\n%s", want, out)
		}
	}
}

func TestConfigGetNeedsExactlyOneKey(t *testing.T) {
	newHome(t)

	if err := cmdConfig([]string{"get"}); !errors.Is(err, errUsage) {
		t.Fatalf("config get sin clave: se esperaba un error de uso, vino %v", err)
	}
	if err := cmdConfig([]string{"get", "a", "b"}); !errors.Is(err, errUsage) {
		t.Fatalf("config get con dos claves: se esperaba un error de uso, vino %v", err)
	}
}

// TestConfigGetPrintsTheEmptyCollectionWhenThereIsNone es el test invertido
// del que decía que el default de index.collection era "argos_vault": ese
// nombre no corresponde a ninguna base. Ahora el default es vacío: no hay
// colección hasta que se cree una base.
func TestConfigGetPrintsTheEmptyCollectionWhenThereIsNone(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := cmdConfig([]string{"get", "index.collection"}); err != nil {
			t.Fatalf("config get: %v", err)
		}
	})
	if strings.TrimSpace(out) != "" {
		t.Fatalf("config get index.collection = %q, want the empty default", strings.TrimSpace(out))
	}
}

func TestConfigGetFailsOnAnUnknownKey(t *testing.T) {
	newHome(t)

	if err := cmdConfig([]string{"get", "no.existe"}); err == nil {
		t.Fatal("config get de una clave desconocida tuvo que fallar")
	}
}

func TestConfigSetNeedsAKeyAndAValue(t *testing.T) {
	newHome(t)

	if err := cmdConfig([]string{"set"}); !errors.Is(err, errUsage) {
		t.Fatalf("config set sin argumentos: se esperaba un error de uso, vino %v", err)
	}
	if err := cmdConfig([]string{"set", "index.dims"}); !errors.Is(err, errUsage) {
		t.Fatalf("config set sin valor: se esperaba un error de uso, vino %v", err)
	}
}

func TestConfigSetWritesTheFileAndTheValueIsReadBack(t *testing.T) {
	home := newHome(t)

	out, _ := captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "index.collection", "mi_coleccion"}); err != nil {
			t.Fatalf("config set: %v", err)
		}
	})
	if !strings.Contains(out, "index.collection = mi_coleccion") {
		t.Fatalf("config set no confirma el valor:\n%s", out)
	}
	if _, err := os.Stat(configPath(t, home)); err != nil {
		t.Fatalf("config set no escribió el archivo: %v", err)
	}
	cfg, err := config.Load(configPath(t, home))
	if err != nil {
		t.Fatalf("releer la config: %v", err)
	}
	if cfg.Index.Collection != "mi_coleccion" {
		t.Fatalf("la config guardada tiene collection = %q", cfg.Index.Collection)
	}
}

func TestConfigSetRejectsAnUnknownKey(t *testing.T) {
	newHome(t)

	if err := cmdConfig([]string{"set", "no.existe", "x"}); !errors.Is(err, errUsage) {
		t.Fatalf("config set de una clave desconocida: se esperaba un error de uso, vino %v", err)
	}
}

// TestConfigSetWarnsWhenTheEnvironmentPinsTheKey pins the aviso: si una
// variable pisa la clave escrita, el archivo no va a tener efecto hasta que
// la variable no esté. La escritura no se bloquea.
func TestConfigSetWarnsWhenTheEnvironmentPinsTheKey(t *testing.T) {
	home := newHome(t)

	_, stderr := captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "qdrant.url", "10.0.0.1:6334"}); err != nil {
			t.Fatalf("config set: %v", err)
		}
	})
	if !strings.Contains(stderr, "ARGOS_QDRANT_URL pisa qdrant.url") {
		t.Fatalf("config set no avisó que la variable pisa la clave:\n%s", stderr)
	}
	// La escritura no se bloquea: el archivo tiene el valor que se pidió.
	stored, err := config.LoadStored(configPath(t, home))
	if err != nil {
		t.Fatalf("releer la config: %v", err)
	}
	if stored.Qdrant.URL != "10.0.0.1:6334" {
		t.Fatalf("el archivo guarda qdrant.url = %q", stored.Qdrant.URL)
	}
}

// TestConfigSetDoesNotFreezeTheEnvironmentInTheFile pins that la vista
// guardada no arrastra el entorno: el archivo conserva lo que tenía.
func TestConfigSetDoesNotFreezeTheEnvironmentInTheFile(t *testing.T) {
	home := newHome(t)
	writeConfigFile(t, home, "qdrant:\n  url: 127.0.0.1:6334\n")

	_, _ = captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "index.collection", "mi_coleccion"}); err != nil {
			t.Fatalf("config set: %v", err)
		}
	})
	stored, err := config.LoadStored(configPath(t, home))
	if err != nil {
		t.Fatalf("releer la config: %v", err)
	}
	// ARGOS_QDRANT_URL está exportada: no puede quedar en el archivo.
	if stored.Qdrant.URL != "127.0.0.1:6334" {
		t.Fatalf("el archivo congela el entorno: qdrant.url = %q", stored.Qdrant.URL)
	}
}

// TestConfigSetDoesNotWarnWhenNoVariablePinsTheKey es el caso contrario: sin
// variable que pise la clave, no hay aviso.
func TestConfigSetDoesNotWarnWhenNoVariablePinsTheKey(t *testing.T) {
	newHome(t)

	_, stderr := captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "index.collection", "mi_coleccion"}); err != nil {
			t.Fatalf("config set: %v", err)
		}
	})
	if strings.Contains(stderr, "pisa") {
		t.Fatalf("config set avisó sin motivo:\n%s", stderr)
	}
}

func TestConfigSetOnIndexDimsWarnsAboutTheExistingBases(t *testing.T) {
	home := newHome(t)
	mgr := db.New(filepath.Join(home, "dbs"))
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Create(db.Meta{
		Name:   "notas",
		Source: corpus,
		Model:  "qwen3-embed-0.6b",
		Dims:   512,
	}); err != nil {
		t.Fatalf("crear la base: %v", err)
	}

	_, stderr := captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "index.dims", "768"}); err != nil {
			t.Fatalf("config set index.dims: %v", err)
		}
	})
	// index.dims sólo aplica a las bases nuevas: avisar evita el
	// "lo cambié y la base sigue igual".
	if !strings.Contains(stderr, "notas") || !strings.Contains(stderr, "dims") {
		t.Fatalf("config set index.dims no avisó sobre la base existente:\n%s", stderr)
	}
}

// --- resetKey ---------------------------------------------------------------

func TestResetKeyNeedsAKey(t *testing.T) {
	newHome(t)

	if err := cmdConfig([]string{"reset"}); !errors.Is(err, errUsage) {
		t.Fatalf("config reset sin clave: se esperaba un error de uso, vino %v", err)
	}
}

// TestResetKeyBringsBackTheDefault es el test invertido del que esperaba
// "argos_vault": el default de index.collection es vacío.
func TestResetKeyBringsBackTheDefault(t *testing.T) {
	home := newHome(t)

	captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "index.collection", "mi_coleccion"}); err != nil {
			t.Fatalf("config set: %v", err)
		}
	})
	out, _ := captureOutput(t, func() {
		if err := cmdConfig([]string{"reset", "index.collection"}); err != nil {
			t.Fatalf("config reset: %v", err)
		}
	})
	if !strings.Contains(out, "(default)") {
		t.Fatalf("config reset no dice que vuelve al default:\n%s", out)
	}
	cfg, err := config.Load(configPath(t, home))
	if err != nil {
		t.Fatalf("releer la config: %v", err)
	}
	if cfg.Index.Collection != "" {
		t.Fatalf("la clave no volvió al default: collection = %q", cfg.Index.Collection)
	}
}

func TestResetKeyOnlyRemovesThatOneKey(t *testing.T) {
	home := newHome(t)

	captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "index.collection", "mi_coleccion"}); err != nil {
			t.Fatalf("config set: %v", err)
		}
		if err := cmdConfig([]string{"set", "index.dims", "512"}); err != nil {
			t.Fatalf("config set index.dims: %v", err)
		}
	})
	captureOutput(t, func() {
		if err := cmdConfig([]string{"reset", "index.collection"}); err != nil {
			t.Fatalf("config reset: %v", err)
		}
	})
	cfg, err := config.Load(configPath(t, home))
	if err != nil {
		t.Fatalf("releer la config: %v", err)
	}
	if cfg.Index.Collection != "" {
		t.Fatalf("la clave reseteada no volvió al default: %q", cfg.Index.Collection)
	}
	if cfg.Index.Dims != 512 {
		t.Fatalf("config reset se llevó otra clave: dims = %d", cfg.Index.Dims)
	}
}

func TestResetKeyFailsWhenTheFileDoesNotExist(t *testing.T) {
	home := newHome(t)

	err := resetKey(configPath(t, home), "index.collection")
	if err == nil {
		t.Fatal("reset de una configuración inexistente tuvo que fallar")
	}
	if !strings.Contains(err.Error(), "no hay configuración") {
		t.Fatalf("reset sin archivo: vino %v", err)
	}
}

func TestResetKeyFailsWhenTheKeyIsNotThere(t *testing.T) {
	home := newHome(t)
	writeConfigFile(t, home, "index:\n  collection: argos_vault\n")

	err := resetKey(configPath(t, home), "index.noexiste")
	if err == nil {
		t.Fatal("reset de una clave inexistente tuvo que fallar")
	}
	if !strings.Contains(err.Error(), "no existe") {
		t.Fatalf("reset de una clave inexistente: vino %v", err)
	}
}

func TestResetKeyFailsWhenTheSectionIsNotThere(t *testing.T) {
	home := newHome(t)
	writeConfigFile(t, home, "index:\n  collection: argos_vault\n")

	err := resetKey(configPath(t, home), "noexiste.clave")
	if err == nil {
		t.Fatal("reset de una sección inexistente tuvo que fallar")
	}
	if !strings.Contains(err.Error(), "no existe") {
		t.Fatalf("reset de una sección inexistente: vino %v", err)
	}
}
