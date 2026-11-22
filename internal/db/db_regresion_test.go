package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Tests de la pasada de regresión con contexto cero (2026-11-19).
// Cada test documenta el comportamiento ACTUAL (el bug); cuando se arregle, el
// test tiene que cambiar. Ver bugs.md.

// --- Create acepta nombres que Remove rechaza -------------------------------

// Create no valida el nombre: escribe el meta.json donde le digan, incluso
// fuera de la raíz de bases. Remove (desde 28e139b) sí valida, así que la base
// queda creada y sin forma de borrarse por la API.
func TestCreateAcceptsNamesThatRemoveRejects(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	for _, name := range []string{"a/b", "../escapada"} {
		if _, err := m.Create(Meta{Name: name, Source: corpus}); err != nil {
			t.Fatalf("Create(%q): %v", name, err)
		}
		if err := m.Remove(name); err == nil {
			t.Errorf("Remove(%q) succeeded: the base should be unremovable", name)
		}
	}
}

// La base con nombre "../escapada" queda fuera de la raíz: invisible para
// List() y para db list.
func TestBaseOutsideTheRootIsInvisible(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	if _, err := m.Create(Meta{Name: "../escapada", Source: corpus}); err != nil {
		t.Fatal(err)
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("List returned %d bases, want 0: %v", len(list), list)
	}
	outside := filepath.Join(filepath.Dir(m.Root), "escapada", "meta.json")
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("meta.json not written outside the root: %v", err)
	}
}

// Get sí alcanza un nombre con separadores: lee el meta.json fuera de la raíz.
func TestGetReachesOutsideTheRoot(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	if _, err := m.Create(Meta{Name: "../escapada", Source: corpus}); err != nil {
		t.Fatal(err)
	}
	meta, err := m.Get("../escapada")
	if err != nil {
		t.Fatalf("Get(%q): %v", "../escapada", err)
	}
	if meta.Name != "../escapada" {
		t.Fatalf("name %q", meta.Name)
	}
}

// ".." existe como directorio (el padre de la raíz), así que unique() lo
// renombra y la base no escapa. Documenta por qué ".." no es igual de grave.
func TestCreateWithDotDotStaysInsideTheRoot(t *testing.T) {
	m := manager(t)
	corpus := source(t, "corpus")
	meta, err := m.Create(Meta{Name: "..", Source: corpus})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(meta.Name, "/") {
		t.Fatalf("name %q escapes the root", meta.Name)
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

// List() usa e.IsDir(), que para un symlink es false: una base enlazada no
// aparece en db list. Pero Get() sí la sigue.
func TestListSkipsSymlinkedBaseButGetFindsIt(t *testing.T) {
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
	if len(list) != 0 {
		t.Fatalf("List returned %d bases, want 0", len(list))
	}
	if _, err := m.Get("enlace"); err != nil {
		t.Fatalf("Get on the symlinked base: %v", err)
	}
}

// Remove borra el symlink, no el directorio real que apunta: la base de
// verdad queda en disco con su meta.json.
func TestRemoveDeletesTheSymlinkNotTheTarget(t *testing.T) {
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
	if _, err := os.Stat(filepath.Join(real, "meta.json")); err != nil {
		t.Fatalf("the real base was deleted too: %v", err)
	}
}

// --- within() con parent vacío o raíz ----------------------------------------

// within(child, "") da true para cualquier path absoluto: una base con
// "source" vacío en su meta.json bloquea la creación de todas las demás.
func TestEmptySourceInAMetaBlocksEveryNewBase(t *testing.T) {
	m := manager(t)
	dir := m.Dir("fantasma")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"),
		[]byte(`{"name":"fantasma","source":""}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := m.Create(Meta{Name: "otra", Source: source(t, "corpus")})
	if err == nil {
		t.Fatal("Create succeeded: it should have been rejected by the overlap rule")
	}
	if !strings.Contains(err.Error(), "fantasma") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// within(child, "/") es false para "/a": una base con source "/" no se
// superpone con una base "/a", aunque "/" la contiene.
func TestRootSourceDoesNotOverlapWithSubdir(t *testing.T) {
	tmp := t.TempDir()
	m := New(filepath.Join(tmp, "dbs"))
	if _, err := m.Create(Meta{Name: "root", Source: "/"}); err != nil {
		t.Fatal(err)
	}
	corpus := filepath.Join(tmp, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(Meta{Name: "sub", Source: corpus}); err != nil {
		t.Fatalf("Create was rejected: the overlap with source %q is not detected", "/")
	}
}

// --- Nombre y colección se desalinean al colisionar --------------------------

// CreateGeneration con colección explícita: si el nombre colisiona, unique()
// lo renombra pero la colección se queda con la del nombre viejo. La base
// nueva termina apuntando a la colección de la base vieja.
func TestGenerationKeepsTheOldCollectionOnCollision(t *testing.T) {
	m := manager(t)
	old, err := m.Create(Meta{Name: "v2", Source: source(t, "a")})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := m.CreateGeneration(Meta{
		Name:       "v2",
		Source:     source(t, "b"),
		Collection: "argos_v2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Name == old.Name {
		t.Fatalf("names collide: %s", fresh.Name)
	}
	if fresh.Collection != old.Collection {
		t.Fatalf("collections differ: %q vs %q", fresh.Collection, old.Collection)
	}
}

// El caso que dispara db reindex: el directorio de la generación anterior
// existe pero su meta.json está roto. Get() falla (el nombre parece libre),
// unique() ve que el directorio existe y renombra, y la colección explícita
// "argos_<nombre viejo>" se queda: la base nueva queda desalineada y escribe
// en la colección que la base vieja usaba.
func TestReindexOnACorruptPreviousGenerationMisalignsNameAndCollection(t *testing.T) {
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
	// db reindex cree que "knowledge-v2" está libre porque Get falla.
	if _, err := m.Get("knowledge-v2"); err == nil {
		t.Fatal("Get on the corrupt generation should fail")
	}
	fresh, err := m.CreateGeneration(Meta{
		Name:       "knowledge-v2",
		Source:     corpus,
		Collection: "argos_knowledge-v2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Name == "knowledge-v2" {
		t.Fatalf("name %q should have been renamed: the directory exists", fresh.Name)
	}
	if fresh.Collection != "argos_knowledge-v2" {
		t.Fatalf("collection %q", fresh.Collection)
	}
	if fresh.Collection == "argos_"+fresh.Name {
		t.Fatalf("base %q and collection %q are aligned: the bug is gone", fresh.Name, fresh.Collection)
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

// No hay ninguna regla que impida que el corpus sea un ancestro de la raíz:
// la base se indexa a sí misma (meta.json y manifest.db adentro).
func TestCorpusContainingTheRootIsAccepted(t *testing.T) {
	tmp := t.TempDir()
	m := New(filepath.Join(tmp, "dbs"))
	if _, err := m.Create(Meta{Name: "self", Source: tmp}); err != nil {
		t.Fatalf("Create should not fail: %v", err)
	}
}

// --- Una base corrupta no cuenta para la regla de superposición -------------

// List() se salta en silencio la base con meta.json roto, así que create()
// no la ve y una segunda base sobre el mismo corpus entra sin quejarse.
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
	// BUG: la base corrupta no bloquea el mismo corpus.
	if _, err := m.Create(Meta{Name: "nueva", Source: corpus}); err != nil {
		t.Fatalf("el bug ya no existe: la superposición se detectó (%v) (borrar este bloque)", err)
	}
}

// --- El nombre del meta.json puede no ser el del directorio ------------------

// db rm hace Get(nombre) -> borra la colección -> Remove(meta.Name). Si el
// name del meta.json no es el del directorio, Remove busca otro path y falla
// DESPUÉS de que la colección ya se borró.
func TestMetaNameDifferentFromDirectoryLeavesTheBaseHalfRemoved(t *testing.T) {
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
	if meta.Name == "realname" {
		t.Fatal("the meta name should differ from the directory name")
	}
	// Paso 3 de db rm: borra meta.Name, no el directorio del que se leyó.
	if err := m.Remove(meta.Name); err == nil {
		t.Fatal("el bug ya no existe: Remove(meta.Name) funcionó (borrar este bloque)")
	}
	// Y el directorio real sigue en disco.
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the directory was removed anyway: %v", err)
	}
}

// --- Dos bases pueden compartir la misma colección --------------------------

// Collection explícita: el paquete no comprueba que ninguna otra base la use.
func TestTwoBasesCanShareTheSameCollection(t *testing.T) {
	m := manager(t)
	if _, err := m.Create(Meta{Name: "a", Source: source(t, "ca"), Collection: "compartida"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(Meta{Name: "b", Source: source(t, "cb"), Collection: "compartida"}); err != nil {
		t.Fatal(err)
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("list %+v", list)
	}
	// BUG: las dos bases apuntan a la misma colección.
	if list[0].Collection != list[1].Collection {
		t.Fatalf("el bug ya no existe: colecciones distintas %q y %q (borrar este bloque)",
			list[0].Collection, list[1].Collection)
	}
}

// --- unique() sigue los symlinks --------------------------------------------

// unique() usa os.Stat, que sigue el enlace: un symlink colgante da ENOENT,
// unique() cree que el nombre está libre y el MkdirAll posterior falla.
func TestUniqueTreatsADanglingSymlinkAsFree(t *testing.T) {
	m := manager(t)
	if err := os.MkdirAll(m.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(m.Root, "enlace")
	if err := os.Symlink(filepath.Join(t.TempDir(), "no-existe"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// BUG: Create falla con "file exists" en vez de elegir otro nombre.
	if _, err := m.Create(Meta{Name: "enlace", Source: source(t, "c")}); err == nil {
		t.Fatal("el bug ya no existe: Create pasó con un symlink colgante (borrar este bloque)")
	}
}
