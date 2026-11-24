package db

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Tests de la pasada de regresión con contexto cero (2026-11-19).
// Cada test documenta el comportamiento ACTUAL (el bug); cuando se arregle, el
// test tiene que cambiar. Ver bugs.md.

// --- Create acepta nombres que Remove rechaza -------------------------------

// Create valida el nombre igual que Remove: un nombre que Remove no puede
// borrar (con separadores, "..") se rechaza en la creación, así que no queda
// ninguna base que la API no pueda quitar.
func TestCreateRejectsTheNamesThatRemoveRejects(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	for _, name := range []string{"a/b", "../escapada", ".."} {
		if _, err := m.Create(Meta{Name: name, Source: corpus}); err == nil {
			t.Errorf("Create(%q) succeeded: the name is not removable", name)
		}
	}
}

// El nombre "../escapada" no llega a escribirse: la base queda dentro de la
// raíz, o no existe.
func TestBaseOutsideTheRootIsNeverCreated(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	if _, err := m.Create(Meta{Name: "../escapada", Source: corpus}); err == nil {
		t.Fatal("Create accepted a traversing name")
	}
	outside := filepath.Join(filepath.Dir(m.Root), "escapada", "meta.json")
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("meta.json written outside the root: %v", err)
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("List returned %d bases, want 0: %v", len(list), list)
	}
}

// Get tampoco alcanza un nombre con separadores: leer una base es leer un
// directorio de la raíz, no cualquier path del disco.
func TestGetDoesNotReachOutsideTheRoot(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	if _, err := m.Create(Meta{Name: "../escapada", Source: corpus}); err == nil {
		t.Fatal("Create accepted a traversing name")
	}
	if _, err := m.Get("../escapada"); err == nil {
		t.Fatal("Get reached outside the root")
	}
}

// Un nombre que no puede ser un directorio no puede ser una base: el error
// de Get dice "no existe", no "pedido roto". Sin el centinela fs.ErrNotExist
// el llamador tenía que adivinar si la base faltaba o el nombre era inválido.
func TestGetWithAnInvalidNameIsAlsoNotFound(t *testing.T) {
	m := manager(t)
	for _, name := range []string{"a/b", "../escapada", "..", "."} {
		_, err := m.Get(name)
		if err == nil {
			t.Fatalf("Get(%q) succeeded: the name is not a directory name", name)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Get(%q) = %v: the error does not say the base does not exist", name, err)
		}
		if !strings.Contains(err.Error(), "invalid name") {
			t.Errorf("Get(%q) = %v: the error does not say the name is invalid", name, err)
		}
	}
}

// ".." ya no se renombra: se rechaza, porque el nombre que se acepta tiene que
// ser el mismo que Remove puede borrar.
func TestCreateRejectsDotDot(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	if _, err := m.Create(Meta{Name: "..", Source: corpus}); err == nil {
		t.Fatal("Create accepted \"..\"")
	}
}

// --- Directorio huérfano: ni se borra ni se reutiliza ------------------------

// Un Create que falla al escribir el meta.json deja el directorio hecho.
// Remove lo rechaza (no es una base) y unique() lo toma como ocupado: el
// nombre queda squateado para siempre.
func TestOrphanDirectoryBlocksTheNameAndCannotBeRemoved(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	orphan := m.Dir("knowledge")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove("knowledge"); err == nil {
		t.Fatal("Remove deleted a directory without meta.json")
	}
	meta, err := m.Create(Meta{Name: "knowledge", Source: corpus})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name == "knowledge" {
		t.Fatal("the orphan directory did not force a new name")
	}
}

// --- List() salta los symlinks, Get() y Remove() no --------------------------

// List() y Get() coinciden: una base enlazada aparece en db list y se puede
// leer. Antes List() la saltaba (e.IsDir() es false para un symlink) y la
// base quedaba invisible.
func TestListShowsTheSymlinkedBaseAndGetFindsIt(t *testing.T) {
	tmp := t.TempDir()
	real := filepath.Join(tmp, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "meta.json"),
		[]byte(`{"name":"real","source":"/tmp/x","collection":"argos_real"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(tmp, "dbs")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root, "enlace")); err != nil {
		t.Fatal(err)
	}
	m := New(root)
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("List returned %d bases, want 1: %+v", len(list), list)
	}
	if list[0].Name != "enlace" {
		t.Fatalf("name %q", list[0].Name)
	}
	if _, err := m.Get("enlace"); err != nil {
		t.Fatalf("Get on the symlinked base: %v", err)
	}
}

// Remove borra la base enlazada entera: el directorio real que apunta y el
// enlace. Si solo se borrara el enlace, el meta.json real quedaría en disco
// apuntando a una colección que el llamador ya borró.
func TestRemoveDeletesTheSymlinkedBaseAndItsTarget(t *testing.T) {
	tmp := t.TempDir()
	real := filepath.Join(tmp, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "meta.json"), []byte(`{"name":"real"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(tmp, "dbs")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "enlace")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	m := New(root)
	if err := m.Remove("enlace"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("the symlink is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(real, "meta.json")); !os.IsNotExist(err) {
		t.Fatalf("the real base survived the removal: %v", err)
	}
}

// --- within() con parent vacío o raíz ----------------------------------------

// within(child, "") ya no es true: una base con "source" vacío en su
// meta.json no bloquea la creación de las demás.
func TestEmptySourceInAMetaBlocksNothing(t *testing.T) {
	m := manager(t)
	dir := m.Dir("fantasma")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"),
		[]byte(`{"name":"fantasma","source":""}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(Meta{Name: "otra", Source: source(t, "corpus")}); err != nil {
		t.Fatalf("Create was rejected by a base with an empty source: %v", err)
	}
}

// within(child, "/") ya no es false para "/a": una base con source "/" se
// superpone con una base "/a", porque "/" la contiene.
//
// La base con source "/" se escribe a mano en disco: crear una base sobre "/"
// ya no es posible (el corpus "/" contiene la raíz de bases).
func TestRootSourceOverlapsWithSubdir(t *testing.T) {
	tmp := t.TempDir()
	m := New(filepath.Join(tmp, "dbs"))
	dir := m.Dir("root")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"),
		[]byte(`{"name":"root","source":"/"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	corpus := filepath.Join(tmp, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(Meta{Name: "sub", Source: corpus}); err == nil {
		t.Fatalf("Create was accepted: the overlap with source %q is not detected", "/")
	}
}

// --- Nombre y colección se desalinean al colisionar --------------------------

// CreateGeneration con la colección de otra base: se rechaza. Antes la base
// nueva terminaba apuntando a la colección de la base vieja y `db rm` de la
// vieja destruía el índice de la nueva.
func TestGenerationRefusesTheCollectionOfAnotherBase(t *testing.T) {
	m := manager(t)
	if _, err := m.Create(Meta{Name: "v2", Source: source(t, "a")}); err != nil {
		t.Fatal(err)
	}
	_, err := m.CreateGeneration(Meta{
		Name:       "v2",
		Source:     source(t, "b"),
		Collection: "argos_v2",
	})
	if err == nil {
		t.Fatal("CreateGeneration aceptó la colección de otra base")
	}
	if !strings.Contains(err.Error(), "argos_v2") {
		t.Fatalf("el error no nombra la colección: %v", err)
	}
}

// El caso que dispara db reindex: el directorio de la generación anterior
// existe pero su meta.json está roto. Get() falla (el nombre parece libre),
// unique() ve que el directorio existe y renombra, y la colección explícita
// "argos_<nombre viejo>" se queda: la base nueva queda desalineada y escribe
// en la colección que la base vieja usaba.
// BUG-1 (invertido): antes, CreateGeneration ignoraba la base corrupta,
// renombraba la generacion nueva y dejaba el mismo nombre apuntando a otra
// coleccion. Ahora la operacion se rechaza: una base que no se puede leer es
// una base que no se puede descartar.
func TestReindexRefusesWhenAPreviousGenerationIsCorrupt(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	if _, err := m.Create(Meta{Name: "knowledge", Source: corpus}); err != nil {
		t.Fatal(err)
	}
	broken := m.Dir("knowledge-v2")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "meta.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := m.CreateGeneration(Meta{
		Name:       "knowledge-v2",
		Source:     corpus,
		Collection: "argos_knowledge-v2",
	})
	if err == nil {
		t.Fatal("CreateGeneration acepto una generacion nueva con una base ilegible en el medio")
	}
	if !strings.Contains(err.Error(), "knowledge-v2") || !strings.Contains(err.Error(), "ilegible") {
		t.Fatalf("el error no nombra la base ilegible: %v", err)
	}
	// El rechazo ocurre antes de escribir: no queda un directorio de mas.
	entries, err := os.ReadDir(m.Root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 { // knowledge + knowledge-v2
		t.Fatalf("se crearon directorios de mas: %d entradas", len(entries))
	}
}

// --- El arreglo de "base corrupta" no llega a la CLI ------------------------

// El orden de db rm en cmd/argosctl es: Get(nombre) -> borrar la colección ->
// Remove(meta.Name). Get() sigue fallando con un meta.json roto, así que la
// base corrupta sigue sin poder borrarse desde la CLI: el arreglo de 28e139b
// está en el sitio equivocado.
func TestCLISequenceStillFailsOnACorruptBase(t *testing.T) {
	m := manager(t)
	dir := m.Dir("rota")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Paso 1 de db rm: leer la base para saber qué colección borrar.
	if _, err := m.Get("rota"); err == nil {
		t.Fatal("Get on the corrupt base should fail")
	}
	// Paso 3 de db rm: borrar el directorio. Este sí funciona.
	if err := m.Remove("rota"); err != nil {
		t.Fatalf("Remove on the corrupt base: %v", err)
	}
}

// --- El corpus puede contener la raíz de bases ------------------------------

// El corpus no puede contener la raíz de bases: la base se indexaría a sí
// misma (su meta.json y su manifest.db adentro).
func TestCorpusContainingTheRootIsRejected(t *testing.T) {
	tmp := t.TempDir()
	m := New(filepath.Join(tmp, "dbs"))
	_, err := m.Create(Meta{Name: "self", Source: tmp})
	if err == nil {
		t.Fatal("Create aceptó un corpus que contiene la raíz de bases")
	}
	if !strings.Contains(err.Error(), "raíz") {
		t.Fatalf("el error no explica el motivo: %v", err)
	}
}

// --- Una base corrupta no cuenta para la regla de superposición -------------

// List() se salta en silencio la base con meta.json roto, así que create()
// no la ve y una segunda base sobre el mismo corpus entra sin quejarse.
//
// INVERTIDO (HIGH A): la base con el meta.json ilegible es una base, y sin
// poder leer su corpus la superposición no se puede validar. Create falla
// cerrado nombrando la base ilegible en vez de dejar pasar la doble
// indexación.
func TestCorruptBaseIsInvisibleToTheOverlapCheck(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	dir := m.Dir("rota")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := m.Create(Meta{Name: "nueva", Source: corpus})
	if err == nil {
		t.Fatal("Create aceptó una base sobre el mismo corpus que una base ilegible: doble indexación")
	}
	if !strings.Contains(err.Error(), "rota") {
		t.Fatalf("el error no nombra la base ilegible: %v", err)
	}
}

// --- El nombre del meta.json puede no ser el del directorio ------------------

// El directorio es la identidad de la base: Get devuelve el nombre del
// directorio, no el que dice el meta.json. Así Remove(meta.Name) borra la
// base real y no otra cosa.
func TestMetaNameDifferentFromDirectoryStillRemovesTheBase(t *testing.T) {
	m := manager(t)
	dir := m.Dir("realname")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"),
		[]byte(`{"name":"otro","source":"/tmp/x","collection":"argos_real"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	meta, err := m.Get("realname")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "realname" {
		t.Fatalf("name %q: the directory is the identity of the base", meta.Name)
	}
	// Paso 3 de db rm: borra meta.Name, que es el directorio del que se leyó.
	if err := m.Remove(meta.Name); err != nil {
		t.Fatalf("Remove(%q): %v", meta.Name, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the base directory survived the removal: %v", err)
	}
}

// --- Dos bases pueden compartir la misma colección --------------------------

// Collection explícita: el paquete comprueba que ninguna otra base la use.
// Dos bases sobre una colección: borrar una borra el índice de la otra.
func TestTwoBasesCannotShareTheSameCollection(t *testing.T) {
	m := manager(t)
	if _, err := m.Create(Meta{Name: "a", Source: source(t, "ca"), Collection: "compartida"}); err != nil {
		t.Fatal(err)
	}
	_, err := m.Create(Meta{Name: "b", Source: source(t, "cb"), Collection: "compartida"})
	if err == nil {
		t.Fatal("Create aceptó una colección que ya usa otra base")
	}
	if !strings.Contains(err.Error(), "compartida") {
		t.Fatalf("el error no nombra la colección: %v", err)
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("list %+v", list)
	}
}

// --- unique() sigue los symlinks --------------------------------------------

// unique() mira el enlace sin seguirlo: un symlink colgante ocupa el nombre
// (el MkdirAll fallaría con "file exists"), así que Create toma otro nombre.
func TestUniqueTreatsADanglingSymlinkAsTaken(t *testing.T) {
	m := manager(t)
	if err := os.MkdirAll(m.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(m.Root, "enlace")
	if err := os.Symlink(filepath.Join(t.TempDir(), "no-existe"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	meta, err := m.Create(Meta{Name: "enlace", Source: source(t, "c")})
	if err != nil {
		t.Fatalf("Create failed with a dangling symlink in the way: %v", err)
	}
	if meta.Name == "enlace" {
		t.Fatalf("name %q: the dangling symlink occupies the name", meta.Name)
	}
}
