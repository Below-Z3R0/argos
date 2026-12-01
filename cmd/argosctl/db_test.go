package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/manifest"
)

// newBase writes a base on disk and returns its metadata. It is the same
// thing `db create` does, minus the vector store: the base is a directory
// with a meta.json and a manifest.
func newBase(t *testing.T, mgr *dbpkg.Manager, name, source, model string, dims int) dbpkg.Meta {
	t.Helper()
	meta, err := mgr.Create(dbpkg.Meta{
		Name:         name,
		Source:       source,
		Model:        model,
		Dims:         dims,
		Quantization: "int8",
	})
	if err != nil {
		t.Fatalf("crear la base %s: %v", name, err)
	}
	return meta
}

// seedManifest fills the manifest of a base with the given files.
func seedManifest(t *testing.T, mgr *dbpkg.Manager, name string, files []manifest.FileState) {
	t.Helper()
	man, err := manifest.Open(mgr.ManifestPath(name))
	if err != nil {
		t.Fatalf("abrir el manifiesto de %s: %v", name, err)
	}
	for _, f := range files {
		if err := man.Put(f); err != nil {
			t.Fatalf("escribir %s en el manifiesto: %v", f.Rel, err)
		}
	}
	if err := man.Close(); err != nil {
		t.Fatalf("cerrar el manifiesto de %s: %v", name, err)
	}
}

// --- db create --------------------------------------------------------------

func TestDBCreateNeedsExactlyOnePath(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	cfg := testConfig(t, home)

	for _, args := range [][]string{nil, {"a", "b"}} {
		_, err := dbCreate(cfg, mgr, args)
		if !errors.Is(err, errUsage) {
			t.Fatalf("db create %v: se esperaba un error de uso, vino %v", args, err)
		}
	}
}

func TestDBCreateRefusesAModelThatIsNotInstalled(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	cfg := testConfig(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}

	// El modelo del catálogo por defecto no está instalado: la base no se
	// puede crear y hay que decirlo antes de tocar el vector store.
	_, err := dbCreate(cfg, mgr, []string{corpus})
	if err == nil {
		t.Fatal("db create con un modelo sin instalar tuvo que fallar")
	}
	if !strings.Contains(err.Error(), "no está instalado") {
		t.Fatalf("db create: se esperaba el aviso de modelo sin instalar, vino %v", err)
	}
	if _, statErr := os.Stat(mgr.Dir("corpus")); !os.IsNotExist(statErr) {
		t.Fatalf("la base quedó en disco tras el fallo: %v", statErr)
	}
}

func TestDBCreateRollsBackWhenQdrantIsUnreachable(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	cfg := testConfig(t, home)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}

	out, _ := captureOutput(t, func() {
		_, err := dbCreate(cfg, mgr, []string{corpus, "--name", "notas"})
		if err == nil {
			t.Fatal("db create sin Qdrant tuvo que fallar")
		}
	})
	_ = out

	// La base se crea antes de hablar con Qdrant y se borra si la
	// colección no se puede dejar lista: un base huérfana en el disco
	// rompería el prune y el listado.
	if _, statErr := os.Stat(mgr.Dir("notas")); !os.IsNotExist(statErr) {
		t.Fatalf("la base quedó en disco tras el fallo de Qdrant: %v", statErr)
	}
	list, err := mgr.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("quedaron bases: %v", list)
	}
}

func TestDBCreateAcceptsTheFlagsBeforeOrAfterThePath(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	cfg := testConfig(t, home)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}

	// Los flags pueden ir antes o después de la ruta: el parser de la
	// biblioteca estándar se detiene en el primer argumento, y la gente
	// escribe `db create ~/x --name y`. Ninguna de las dos formas puede
	// terminar en un error de uso.
	for _, args := range [][]string{
		{"--name", "uno", "--model", "qwen3-embed-0.6b", corpus},
		{corpus, "--name", "dos", "--model", "qwen3-embed-0.6b"},
	} {
		captureOutput(t, func() {
			_, err := dbCreate(cfg, mgr, args)
			if err == nil {
				t.Fatal("db create sin Qdrant tuvo que fallar")
			}
			if errors.Is(err, errUsage) {
				t.Fatalf("db create %v: los flags tienen que aceptarse en cualquier posición", args)
			}
		})
	}
}

// --- db list ----------------------------------------------------------------

func TestDBListWithoutBasesExplainsHowToCreateOne(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)

	out, _ := captureOutput(t, func() {
		if err := dbList(mgr); err != nil {
			t.Fatalf("db list: %v", err)
		}
	})
	if !strings.Contains(out, "sin bases") {
		t.Fatalf("db list sin bases: %v", out)
	}
}

func TestDBListShowsEveryBase(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)

	out, _ := captureOutput(t, func() {
		if err := dbList(mgr); err != nil {
			t.Fatalf("db list: %v", err)
		}
	})
	for _, want := range []string{"NOMBRE", "notas", "qwen3-embed-0.6b", "512"} {
		if !strings.Contains(out, want) {
			t.Fatalf("db list no menciona %q:\n%s", want, out)
		}
	}
}

// --- db info ----------------------------------------------------------------

func TestDBInfoNeedsExactlyOneName(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)

	for _, args := range [][]string{nil, {"a", "b"}} {
		if err := dbInfo(mgr, args); !errors.Is(err, errUsage) {
			t.Fatalf("db info %v: se esperaba un error de uso, vino %v", args, err)
		}
	}
}

func TestDBInfoShowsTheMetadataAndTheCountsOfTheManifest(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "a.md", Hash: "h1", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
		{Rel: "b.md", Hash: "h2", Chunks: []manifest.ChunkRef{{ID: "c2", Hash: "h2"}, {ID: "c3", Hash: "h3"}}},
	})

	out, _ := captureOutput(t, func() {
		if err := dbInfo(mgr, []string{"notas"}); err != nil {
			t.Fatalf("db info: %v", err)
		}
	})
	for _, want := range []string{"notas", "argos_notas", "qwen3-embed-0.6b", "512", "int8"} {
		if !strings.Contains(out, want) {
			t.Fatalf("db info no menciona %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "archivos   2") {
		t.Fatalf("db info no cuenta los archivos:\n%s", out)
	}
	if !strings.Contains(out, "chunks     3") {
		t.Fatalf("db info no cuenta los chunks:\n%s", out)
	}
}

func TestDBInfoFailsOnAnUnknownBase(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)

	if err := dbInfo(mgr, []string{"no-existe"}); err == nil {
		t.Fatal("db info de una base inexistente tuvo que fallar")
	}
}

// --- db stats ---------------------------------------------------------------

func TestDBStatsNeedsAName(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)

	if err := dbStats(mgr, nil); !errors.Is(err, errUsage) {
		t.Fatalf("db stats sin nombre: se esperaba un error de uso, vino %v", err)
	}
}

func TestDBStatsGroupsTheFilesByExtension(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "a.md", Hash: "h1", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
		{Rel: "b.md", Hash: "h2", Chunks: []manifest.ChunkRef{{ID: "c2", Hash: "h2"}}},
		{Rel: "c.txt", Hash: "h3", Chunks: []manifest.ChunkRef{{ID: "c3", Hash: "h3"}}},
		{Rel: "sin-extension", Hash: "h4"},
	})

	out, _ := captureOutput(t, func() {
		if err := dbStats(mgr, []string{"notas"}); err != nil {
			t.Fatalf("db stats: %v", err)
		}
	})
	for _, want := range []string{".md", ".txt", "(sin extensión)", "total"} {
		if !strings.Contains(out, want) {
			t.Fatalf("db stats no menciona %q:\n%s", want, out)
		}
	}
}

func TestDBStatsAsJSONCountsTheFilesAndTheChunks(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "a.md", Hash: "h1", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
		{Rel: "b.md", Hash: "h2", Chunks: []manifest.ChunkRef{{ID: "c2", Hash: "h2"}}},
	})

	out, _ := captureOutput(t, func() {
		if err := dbStats(mgr, []string{"notas", "--json"}); err != nil {
			t.Fatalf("db stats --json: %v", err)
		}
	})
	var got struct {
		DB     string                    `json:"db"`
		Files  int                       `json:"files"`
		Chunks int                       `json:"chunks"`
		ByExt  map[string]map[string]int `json:"by_ext"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("la salida de db stats --json no es JSON: %v\n%s", err, out)
	}
	if got.DB != "notas" || got.Files != 2 || got.Chunks != 2 {
		t.Fatalf("db stats --json cuenta mal: %+v", got)
	}
	if got.ByExt[".md"]["files"] != 2 {
		t.Fatalf("db stats --json no agrupa por extensión: %+v", got.ByExt)
	}
}

// --- db docs ----------------------------------------------------------------

func TestDBDocsNeedsAName(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)

	if err := dbDocs(mgr, nil); !errors.Is(err, errUsage) {
		t.Fatalf("db docs sin nombre: se esperaba un error de uso, vino %v", err)
	}
}

func TestDBDocsListsTheFilesAndHowManyThereAre(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "b.md", Hash: "h2", Chunks: []manifest.ChunkRef{{ID: "c2", Hash: "h2"}}},
		{Rel: "a.md", Hash: "h1", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
	})

	out, _ := captureOutput(t, func() {
		if err := dbDocs(mgr, []string{"notas"}); err != nil {
			t.Fatalf("db docs: %v", err)
		}
	})
	if !strings.Contains(out, "a.md") || !strings.Contains(out, "b.md") {
		t.Fatalf("db docs no lista los archivos:\n%s", out)
	}
	if !strings.Contains(out, "2 de 2 documentos") {
		t.Fatalf("db docs no cuenta los documentos:\n%s", out)
	}
	// El listado sale ordenado por ruta, no por hash.
	if strings.Index(out, "a.md") > strings.Index(out, "b.md") {
		t.Fatalf("db docs no ordena por ruta:\n%s", out)
	}
}

func TestDBDocsRespectsTheOffsetAndTheLimit(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "a.md", Hash: "h1", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
		{Rel: "b.md", Hash: "h2", Chunks: []manifest.ChunkRef{{ID: "c2", Hash: "h2"}}},
		{Rel: "c.md", Hash: "h3", Chunks: []manifest.ChunkRef{{ID: "c3", Hash: "h3"}}},
	})

	out, _ := captureOutput(t, func() {
		if err := dbDocs(mgr, []string{"notas", "--offset", "1", "--limit", "1"}); err != nil {
			t.Fatalf("db docs --offset --limit: %v", err)
		}
	})
	if strings.Contains(out, "a.md") {
		t.Fatalf("db docs ignoró el offset:\n%s", out)
	}
	if !strings.Contains(out, "b.md") {
		t.Fatalf("db docs ignoró el offset:\n%s", out)
	}
	if strings.Contains(out, "c.md") {
		t.Fatalf("db docs ignoró el límite:\n%s", out)
	}
	if !strings.Contains(out, "1 de 3 documentos") {
		t.Fatalf("db docs no cuenta la ventana:\n%s", out)
	}
}

func TestDBDocsAsJSONCarriesThePathTheChunksAndTheHash(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "a.md", Hash: "abcdef0123456789", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
	})

	out, _ := captureOutput(t, func() {
		if err := dbDocs(mgr, []string{"notas", "--json"}); err != nil {
			t.Fatalf("db docs --json: %v", err)
		}
	})
	var got struct {
		DB    string `json:"db"`
		Total int    `json:"total"`
		Docs  []struct {
			Path   string `json:"path"`
			Chunks int    `json:"chunks"`
			Hash   string `json:"hash"`
		} `json:"documents"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("la salida de db docs --json no es JSON: %v\n%s", err, out)
	}
	if got.DB != "notas" || got.Total != 1 || len(got.Docs) != 1 {
		t.Fatalf("db docs --json cuenta mal: %+v", got)
	}
	if got.Docs[0].Path != "a.md" || got.Docs[0].Chunks != 1 || got.Docs[0].Hash != "abcdef0123456789" {
		t.Fatalf("db docs --json no describe el documento: %+v", got.Docs[0])
	}
}

// --- db reindex -------------------------------------------------------------

func TestDBReindexNeedsAName(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)

	if err := dbReindex(testConfig(t, home), mgr, nil); !errors.Is(err, errUsage) {
		t.Fatalf("db reindex sin nombre: se esperaba un error de uso, vino %v", err)
	}
}

func TestDBReindexCreatesANewGenerationOverTheSameCorpus(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	cfg := testConfig(t, home)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)

	out, _ := captureOutput(t, func() {
		if err := dbReindex(cfg, mgr, []string{"notas"}); err != nil {
			t.Fatalf("db reindex: %v", err)
		}
	})
	if !strings.Contains(out, "notas-v2") {
		t.Fatalf("db reindex no anuncia la generación nueva:\n%s", out)
	}
	// La base vieja sigue viva: es el punto de una generación.
	if _, err := mgr.Get("notas"); err != nil {
		t.Fatalf("la base original desapareció: %v", err)
	}
	fresh, err := mgr.Get("notas-v2")
	if err != nil {
		t.Fatalf("no se creó la generación nueva: %v", err)
	}
	if fresh.Model != "qwen3-embed-0.6b" || fresh.Dims != 512 {
		t.Fatalf("la generación nueva no heredó el modelo: %+v", fresh)
	}
	if fresh.Collection != "argos_notas-v2" {
		t.Fatalf("la generación nueva no tiene su propia colección: %+v", fresh)
	}
}

func TestDBReindexWithANewModelNeedsThatModelInstalled(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	cfg := testConfig(t, home)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)

	captureOutput(t, func() {
		err := dbReindex(cfg, mgr, []string{"notas", "--new-model", "e5-base"})
		if err == nil {
			t.Fatal("db reindex con un modelo sin instalar tuvo que fallar")
		}
		if !strings.Contains(err.Error(), "no está instalado") {
			t.Fatalf("db reindex: se esperaba el aviso de modelo sin instalar, vino %v", err)
		}
	})
	if _, err := mgr.Get("notas-v2"); err == nil {
		t.Fatal("se creó una generación con un modelo que no está instalado")
	}
}

func TestDBReindexFailsOnAnUnknownBase(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)

	if err := dbReindex(testConfig(t, home), mgr, []string{"no-existe"}); err == nil {
		t.Fatal("db reindex de una base inexistente tuvo que fallar")
	}
}

// --- db rm (complemento del test que ya existía) ---------------------------

func TestDBRemoveWithoutForceExplainsWhatItIsAboutToDo(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)

	err := dbRemove(testConfig(t, home), mgr, []string{"notas"})
	if err == nil {
		t.Fatal("db rm sin --force tuvo que fallar")
	}
	if !strings.Contains(err.Error(), "--force") {
		t.Fatalf("db rm sin --force: el error tiene que pedir --force, vino %v", err)
	}
	if _, statErr := os.Stat(mgr.Dir("notas")); statErr != nil {
		t.Fatalf("la base se borró sin --force: %v", statErr)
	}
}

func TestDBRemoveFailsOnAnUnknownBase(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)

	if err := dbRemove(testConfig(t, home), mgr, []string{"no-existe", "--force"}); err == nil {
		t.Fatal("db rm de una base inexistente tuvo que fallar")
	}
}
