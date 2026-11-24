package db

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- derivación del nombre y de la colección -------------------------------

// La colección se deriva del nombre final de la base (después del sufijo de
// colisión), nunca del nombre pedido a mano.
func TestCollectionFollowsTheFinalName(t *testing.T) {
	m := manager(t)
	a, err := m.Create(Meta{Name: "vault", Source: source(t, "a")})
	if err != nil {
		t.Fatal(err)
	}
	if a.Collection != "argos_vault" {
		t.Fatalf("collection %q", a.Collection)
	}
	// Segundo base con el mismo nombre pedido: cambia el nombre final...
	b, err := m.Create(Meta{Name: "vault", Source: source(t, "b")})
	if err != nil {
		t.Fatal(err)
	}
	if b.Name == a.Name {
		t.Fatalf("names collide: %s", b.Name)
	}
	// ...y la colección derivada tiene que seguir a la base, no al nombre pedido.
	if b.Collection != "argos_"+b.Name {
		t.Fatalf("collection %q does not follow name %q", b.Collection, b.Name)
	}
	if b.Collection == a.Collection {
		t.Fatalf("two bases share the collection %q", b.Collection)
	}
}

// El sufijo de colisión es un nombre de base utilizable: mismo prefijo, hex.
func TestCollisionSuffixShape(t *testing.T) {
	m := manager(t)
	if _, err := m.Create(Meta{Name: "vault", Source: source(t, "a")}); err != nil {
		t.Fatal(err)
	}
	b, err := m.Create(Meta{Name: "vault", Source: source(t, "b")})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.Name, "vault-") {
		t.Fatalf("name %q", b.Name)
	}
	suffix := strings.TrimPrefix(b.Name, "vault-")
	if len(suffix) != 4 {
		t.Fatalf("suffix %q is not 4 chars", suffix)
	}
	if _, err := hex.DecodeString(suffix); err != nil {
		t.Fatalf("suffix %q is not hex: %v", suffix, err)
	}
}

// Un nombre pedido a mano también pasa por Slugify: el mismo nombre deriva
// igual venga del flag o de la carpeta, y la colección queda con un nombre
// válido para Qdrant ([a-zA-Z0-9_-]).
// Ver bugs.md → "LOW — El nombre explícito no pasa por Slugify".
func TestExplicitNameIsSlugified(t *testing.T) {
	m := manager(t)
	meta, err := m.Create(Meta{Name: "Mi Base", Source: source(t, "corpus")})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "mi-base" {
		t.Fatalf("name %q", meta.Name)
	}
	if meta.Collection != "argos_mi-base" {
		t.Fatalf("collection %q", meta.Collection)
	}
}

// La colección se puede pasar explícita y no lleva el prefijo argos_.
// Ver bugs.md → "La colección se puede elegir a mano".
func TestExplicitCollectionIsAcceptedVerbatim(t *testing.T) {
	m := manager(t)
	meta, err := m.Create(Meta{Name: "x", Source: source(t, "c"), Collection: "mi_coleccion"})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Collection != "mi_coleccion" {
		t.Fatalf("collection %q", meta.Collection)
	}
	got, err := m.Get("x")
	if err != nil {
		t.Fatal(err)
	}
	if got.Collection != "mi_coleccion" {
		t.Fatalf("stored collection %q", got.Collection)
	}
}

// --- metadatos por base -----------------------------------------------------

// Los metadatos que hacen que una base recuerde con qué modelo se indexó
// tienen que sobrevivir el viaje a disco y volver.
func TestMetaRoundTrip(t *testing.T) {
	m := manager(t)
	meta, err := m.Create(Meta{
		Name:         "knowledge",
		Source:       source(t, "corpus"),
		Model:        "bge-m3",
		Dims:         1024,
		Quantization: "int8",
	})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Created.IsZero() {
		t.Fatal("created was not stamped")
	}
	if meta.Created.Location().String() != "UTC" {
		t.Fatalf("created is %s, want UTC", meta.Created.Location())
	}
	got, err := m.Get("knowledge")
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "bge-m3" || got.Dims != 1024 || got.Quantization != "int8" {
		t.Fatalf("meta %+v", got)
	}
	if !got.Created.Equal(meta.Created) {
		t.Fatalf("created %s != %s", got.Created, meta.Created)
	}
	if !filepath.IsAbs(got.Source) {
		t.Fatalf("source %q is not absolute", got.Source)
	}
}

// El archivo en disco es un JSON legible con los nombres de campo del contrato.
func TestMetaJSONShape(t *testing.T) {
	m := manager(t)
	if _, err := m.Create(Meta{Name: "k", Source: source(t, "c"), Model: "m", Dims: 8}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(m.Dir("k"), "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"name", "source", "collection", "model", "dims", "quantization", "created"} {
		if _, ok := fields[want]; !ok {
			t.Fatalf("meta.json has no field %q: %s", want, raw)
		}
	}
}

// El manifiesto bbolt vive dentro del directorio de la base.
func TestManifestPathLivesInsideTheBase(t *testing.T) {
	m := manager(t)
	if _, err := m.Create(Meta{Name: "k", Source: source(t, "c")}); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(m.Dir("k"), "manifest.db")
	if got := m.ManifestPath("k"); got != want {
		t.Fatalf("manifest path %q, want %q", got, want)
	}
	if !strings.HasPrefix(m.ManifestPath("k"), m.Dir("k")+string(filepath.Separator)) {
		t.Fatal("manifest is not inside the base dir")
	}
}

// --- registro corrupto ------------------------------------------------------

// Un meta.json ilegible hace fallar Get...
func TestGetCorruptMeta(t *testing.T) {
	m := manager(t)
	dir := filepath.Join(m.Root, "roto")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte("{esto no es json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get("roto"); err == nil {
		t.Fatal("expected an error for a corrupt meta.json")
	} else if !strings.Contains(err.Error(), "roto") {
		t.Fatalf("error does not name the base: %v", err)
	}
}

// ...y List se lo salta en silencio: la base corrupta desaparece del listado.
func TestListSkipsCorruptBase(t *testing.T) {
	m := manager(t)
	if _, err := m.Create(Meta{Name: "buena", Source: source(t, "a")}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.Root, "rota")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte("no json"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "buena" {
		t.Fatalf("list %+v", list)
	}
}

// Un directorio sin meta.json tampoco es una base.
func TestListSkipsIncompleteDir(t *testing.T) {
	m := manager(t)
	if _, err := m.Create(Meta{Name: "buena", Source: source(t, "a")}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.Root, "vacia"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Un archivo suelto en el root tampoco.
	if err := os.WriteFile(filepath.Join(m.Root, "notas.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "buena" {
		t.Fatalf("list %+v", list)
	}
}

// Una base corrupta TIENE que poder borrarse: es la que el operador necesita
// sacar. Antes Remove exigía un Get previo y fallaba justo en ese caso.
func TestRemoveCorruptBaseWorks(t *testing.T) {
	m := manager(t)
	dir := filepath.Join(m.Root, "rota")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove("rota"); err != nil {
		t.Fatalf("Remove on a corrupt base: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the directory survived the removal: %v", err)
	}
}

// La colección NO se recalcula cuando viene explícita y el nombre cambia por
// colisión: la base y su colección quedan desalineadas.
// Ver bugs.md → "El nombre único y la colección se pueden desalinear".
// Si este test falla, el bug se arregló y hay que borrar el bloque de abajo.
func TestExplicitCollectionDoesNotFollowTheUniqueName(t *testing.T) {
	m := manager(t)
	// Un directorio ocupa el nombre pedido pero no es una base (sin meta.json).
	if err := os.MkdirAll(filepath.Join(m.Root, "v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	meta, err := m.Create(Meta{Name: "v2", Source: source(t, "c"), Collection: "argos_v2"})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name == "v2" {
		t.Fatalf("expected a unique suffix, got %q", meta.Name)
	}
	if meta.Collection != "argos_v2" {
		t.Fatalf("collection %q", meta.Collection)
	}
	// BUG: la base se llama %q pero su colección es %q. El nombre único y la
	// colección explícita se contradicen.
	if meta.Collection == "argos_"+meta.Name {
		t.Fatalf("el bug de desalineación ya no existe: base %q, colección %q (borrar este bloque)",
			meta.Name, meta.Collection)
	}
}

// --- list y remove ----------------------------------------------------------

// List ordena por nombre.
func TestListIsSorted(t *testing.T) {
	m := manager(t)
	for _, n := range []string{"c", "a", "b"} {
		if _, err := m.Create(Meta{Name: n, Source: source(t, n)}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	got := []string{list[0].Name, list[1].Name, list[2].Name}
	want := []string{"a", "b", "c"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("list %v, want %v", got, want)
		}
	}
}

// Un root inexistente no es un error: no hay bases.
func TestListOnMissingRoot(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "no-existe"))
	list, err := m.List()
	if err != nil {
		t.Fatalf("err %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("list %+v", list)
	}
}

// Un root que no es un directorio sí es un error.
func TestListOnBrokenRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "archivo")
	if err := os.WriteFile(root, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(root).List(); err == nil {
		t.Fatal("expected an error when the root is not a directory")
	}
}

// Get sobre una base inexistente nombra la base en el error.
func TestGetMissingBase(t *testing.T) {
	m := manager(t)
	_, err := m.Get("no-existe")
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "no-existe") {
		t.Fatalf("error does not name the base: %v", err)
	}
}

// Remove borra el directorio completo de la base (metadatos + manifiesto) y no
// toca nada fuera de él. La colección es de otro dueño.
func TestRemoveDeletesOnlyTheBaseDir(t *testing.T) {
	m := manager(t)
	src := source(t, "corpus")
	if _, err := m.Create(Meta{Name: "k", Source: src}); err != nil {
		t.Fatal(err)
	}
	other := source(t, "otro")
	if _, err := m.Create(Meta{Name: "otra", Source: other}); err != nil {
		t.Fatal(err)
	}
	// Un manifiesto ficticio dentro de la base.
	if err := os.WriteFile(m.ManifestPath("k"), []byte("bolt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove("k"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.Dir("k")); !os.IsNotExist(err) {
		t.Fatalf("the base dir survived: %v", err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("the corpus was deleted: %v", err)
	}
	if _, err := m.Get("otra"); err != nil {
		t.Fatalf("the other base was affected: %v", err)
	}
}

// --- superposición ----------------------------------------------------------

// La regla es bidireccional: un subdirectorio de una base existente se
// rechaza, y también una base que contenga a otra existente.
func TestOverlapIsBidirectional(t *testing.T) {
	m := manager(t)
	parent := source(t, "vault")
	child := filepath.Join(parent, "sub")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(Meta{Name: "outer", Source: parent}); err != nil {
		t.Fatal(err)
	}
	// Hijo de una base existente: rechazado.
	if _, err := m.Create(Meta{Name: "inner", Source: child}); err == nil {
		t.Fatal("expected an overlap error for a subdirectory")
	}
	// Padre de una base existente: también rechazado.
	m2 := manager(t)
	if _, err := m2.Create(Meta{Name: "inner", Source: child}); err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Create(Meta{Name: "outer", Source: parent}); err == nil {
		t.Fatal("expected an overlap error for a parent directory")
	}
}

// within() usa el separador: /a/bc no está dentro de /a/b.
func TestWithinUsesPathSeparator(t *testing.T) {
	cases := []struct {
		child, parent string
		want          bool
	}{
		{"/a/b", "/a/b", true},
		{"/a/b/c", "/a/b", true},
		{"/a/bc", "/a/b", false},
		{"/a/b", "/a", true},
		{"/ab", "/a", false},
		{"/a/b", "/a/b/c", false},
		{"/a", "", false},
		{"", "/a", false},
		{"/a", "/", true},
		{"/", "/", true},
		{"/", "/a", false},
	}
	for _, c := range cases {
		if got := within(c.child, c.parent); got != c.want {
			t.Fatalf("within(%q,%q)=%v, want %v", c.child, c.parent, got, c.want)
		}
	}
}

// La comparación resuelve los symlinks: un symlink al mismo corpus SÍ se
// detecta como superposición. Ver bugs.md → "MEDIUM — La superposición se
// compara por path léxico, no por path resuelto".
func TestOverlapResolvesSymlinks(t *testing.T) {
	m := manager(t)
	real := source(t, "vault")
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := m.Create(Meta{Name: "real", Source: real}); err != nil {
		t.Fatal(err)
	}
	// La misma carpeta, alcanzada por otro path: entra sin quejarse.
	if _, err := m.Create(Meta{Name: "alias", Source: link}); err == nil {
		t.Fatal("Create accepted the symlinked corpus: the same tree is indexed twice")
	}
}

// Generación: el mismo Source exacto sí se permite, un subdirectorio no.
func TestGenerationOnlyAllowsTheExactSameSource(t *testing.T) {
	m := manager(t)
	src := source(t, "vault")
	sub := filepath.Join(src, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(Meta{Name: "v1", Source: src}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateGeneration(Meta{Name: "v2", Source: src}); err != nil {
		t.Fatalf("generation of the same corpus rejected: %v", err)
	}
	if _, err := m.CreateGeneration(Meta{Name: "v3", Source: sub}); err == nil {
		t.Fatal("expected an overlap error for a generation over a subdirectory")
	}
}

// El nombre de la base no puede salir del root: un nombre con separadores se
// rechaza en la creación.
// Ver bugs.md → "MEDIUM — Create acepta nombres que Remove rechaza".
func TestNameCannotEscapeTheRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "dbs")
	m := New(root)
	if _, err := m.Create(Meta{Name: "../escapada", Source: source(t, "c")}); err == nil {
		t.Fatal("Create accepted the traversing name")
	}
	// Nada se escribió fuera del root de dbs.
	outside := filepath.Join(base, "escapada", "meta.json")
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("metadata written outside the root: %v", err)
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("list %+v", list)
	}
}

// El path guardado envejece: si el corpus se movió, la base vieja sigue
// apuntando al path viejo, que ya no existe. La regla de superposición no
// puede descartar que el corpus nuevo sea el mismo contenido, así que Create
// falla cerrado y dice qué base hay que quitar.
// Ver bugs.md → "LOW — El path guardado envejece si el corpus se mueve".
func TestOverlapAgainstAStalePath(t *testing.T) {
	m := manager(t)
	old := source(t, "vault")
	if _, err := m.Create(Meta{Name: "v1", Source: old}); err != nil {
		t.Fatal(err)
	}
	// El corpus "se movió": el path viejo ya no existe.
	if err := os.RemoveAll(old); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "vault")
	if err := os.MkdirAll(moved, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := m.Create(Meta{Name: "v2", Source: moved})
	if err == nil {
		t.Fatal("Create aceptó un corpus mientras una base apunta a un origen que ya no existe")
	}
	if !strings.Contains(err.Error(), "v1") {
		t.Fatalf("el error no nombra la base con el path viejo: %v", err)
	}
	// Quitada la base con el origen muerto, el corpus nuevo entra.
	if err := m.Remove("v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(Meta{Name: "v2", Source: moved}); err != nil {
		t.Fatalf("Create rechazado sin la base que apuntaba al path viejo: %v", err)
	}
}

// Si el root no se puede leer, la comprobación de superposición no puede
// hacerse: Create falla en vez de dejar pasar cualquier corpus.
// Ver bugs.md → "MEDIUM — Si List() falla, toda la protección por superposición
// desaparece".
func TestOverlapCheckFailsClosedWhenTheRootCannotBeRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root the permission bits do not restrict anything")
	}
	m := manager(t)
	parent := source(t, "vault")
	child := filepath.Join(parent, "sub")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	// El root se vuelve ilegible: ReadDir falla, pero mkdir sigue funcionando.
	if err := os.MkdirAll(m.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(m.Root, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(m.Root, 0o755) })
	if _, err := m.List(); err == nil {
		t.Skip("the root is still readable")
	}
	// Con el root ilegible no hay bases contra las que comparar: Create no
	// puede validar la superposición y dice que no, en vez de dejarlo pasar.
	_, err := m.Create(Meta{Name: "inner", Source: child})
	if err == nil {
		t.Fatal("Create succeeded without being able to check the overlap rule")
	}
	if !strings.Contains(err.Error(), "superposici") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// --- validaciones de create -------------------------------------------------

// Source vacío: error explícito.
func TestCreateRequiresSource(t *testing.T) {
	m := manager(t)
	if _, err := m.Create(Meta{Name: "x"}); err == nil {
		t.Fatal("expected an error for an empty source")
	}
}

// Un archivo (no un directorio) no es un corpus válido.
func TestCreateRejectsFileSource(t *testing.T) {
	m := manager(t)
	file := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(Meta{Name: "x", Source: file}); err == nil {
		t.Fatal("expected an error for a file source")
	}
}

// Si el root no es un directorio, la creación falla al mkdir.
func TestCreateFailsWhenRootIsNotADirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "archivo")
	if err := os.WriteFile(root, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(root)
	if _, err := m.Create(Meta{Name: "x", Source: source(t, "c")}); err == nil {
		t.Fatal("expected an error when the root is not a directory")
	}
}

// Un base puede no tener modelo ni dims: el paquete no los valida.
// Ver bugs.md → "No se valida que Dims coincida con el modelo".
func TestCreateDoesNotValidateModelOrDims(t *testing.T) {
	m := manager(t)
	meta, err := m.Create(Meta{Name: "x", Source: source(t, "c")})
	if err != nil {
		t.Fatalf("expected the empty model/dims to be accepted: %v", err)
	}
	if meta.Model != "" || meta.Dims != 0 {
		t.Fatalf("meta %+v", meta)
	}
}

// Los dims se guardan como vienen: el paquete no los contrasta con el modelo.
// Ver bugs.md → "No se valida que Dims coincida con el modelo".
func TestCreateAcceptsMismatchedDims(t *testing.T) {
	m := manager(t)
	meta, err := m.Create(Meta{Name: "x", Source: source(t, "c"), Model: "bge-m3", Dims: 1024})
	if err != nil {
		t.Fatalf("expected the mismatched dims to be accepted: %v", err)
	}
	if meta.Dims != 1024 {
		t.Fatalf("dims %d", meta.Dims)
	}
	// Y con dims 0 también.
	if _, err := m.Create(Meta{Name: "y", Source: source(t, "d"), Model: "bge-m3", Dims: 0}); err != nil {
		t.Fatalf("expected dims 0 to be accepted: %v", err)
	}
}
