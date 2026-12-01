package registry

import (
	"strings"
	"testing"
)

// --- BUG-2: el override del usuario tiene que llegar al metadata ---------
//
// El archivo del usuario tiene dos secciones con propósitos distintos:
// `models:` (entradas nuevas y pines) y `overrides:` (cambios de metadata
// sobre modelos que ya existen). Los cambios de metadata se descartaban en
// silencio: el usuario editaba ram_mb, default_dims, tier, task, prefixes o
// query_instruction y el modelo volvía con los valores embebidos.

func TestLoadFileOverrideChangesTheMetadataOfAnExistingModel(t *testing.T) {
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	ref, err := base.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}

	path := writeUserCatalog(t, `
overrides:
  - id: qwen3-embed-0.6b
    tier: quality
    query_instruction: "custom instruction"
    prefixes:
      query: "Q: "
    specs:
      default_dims: 256
      ram_mb: 3000
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	m, err := got.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}
	if m.Tier != "quality" {
		t.Errorf("tier = %q, want quality", m.Tier)
	}
	if m.QueryInstruction != "custom instruction" {
		t.Errorf("query_instruction = %q", m.QueryInstruction)
	}
	if m.Prefixes.Query != "Q: " {
		t.Errorf("prefixes.query = %q", m.Prefixes.Query)
	}
	if m.Specs.DefaultDims != 256 {
		t.Errorf("specs.default_dims = %d, want 256", m.Specs.DefaultDims)
	}
	if m.Specs.RAMMB != 3000 {
		t.Errorf("specs.ram_mb = %d, want 3000", m.Specs.RAMMB)
	}
	// Lo que el override no toca sigue viniendo del catálogo embebido.
	if m.Name != ref.Name {
		t.Errorf("name = %q, want %q", m.Name, ref.Name)
	}
	if m.Specs.Dims != ref.Specs.Dims {
		t.Errorf("specs.dims = %d, want %d", m.Specs.Dims, ref.Specs.Dims)
	}
	if m.Homepage != ref.Homepage {
		t.Errorf("homepage = %q, want %q", m.Homepage, ref.Homepage)
	}
	if len(m.Files) != len(ref.Files) {
		t.Fatalf("files = %d, want %d", len(m.Files), len(ref.Files))
	}
}

func TestLoadFileOverrideAlsoPinsTheFiles(t *testing.T) {
	path := writeUserCatalog(t, `
overrides:
  - id: qwen3-embed-0.6b
    tier: quality
    files:
      - dest: model.onnx
        sha256: "abc123"
        size_bytes: 42
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	m, err := got.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}
	var pinned bool
	for _, f := range m.Files {
		if f.Dest != "model.onnx" {
			continue
		}
		pinned = true
		if f.SHA256 != "abc123" || f.SizeBytes != 42 {
			t.Fatalf("the pin was not applied: %+v", f)
		}
		if !strings.HasPrefix(f.URL, "https://") {
			t.Fatalf("the override replaced the catalogue URL: %s", f.URL)
		}
	}
	if !pinned {
		t.Fatal("model.onnx not found in the merged entry")
	}
}

func TestLoadFileOverrideForAnUnknownModelIsRejected(t *testing.T) {
	// Un override que nombra un modelo que no existe es un error: el
	// archivo se ignora y el catálogo embebido sigue sirviendo.
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	path := writeUserCatalog(t, `
overrides:
  - id: does-not-exist
    tier: quality
`)
	var got *Catalog
	var loadErr error
	out := captureStderr(t, func() {
		got, loadErr = LoadFile(path)
	})
	if loadErr != nil {
		t.Fatalf("a bad override must not fail the load: %v", loadErr)
	}
	if got == nil || len(got.Models) != len(base.Models) {
		t.Fatalf("expected the embedded catalogue (%d models), got %v", len(base.Models), got)
	}
	if !strings.Contains(out, "does-not-exist") {
		t.Fatalf("the warning must name the model, got %q", out)
	}
}

func TestLoadFileModelsSectionStillOnlyTakesPins(t *testing.T) {
	// La sección `models:` sigue siendo la de las entradas y los pines: un
	// id existente sólo recibe los pines, su metadata no se toca. La
	// diferencia entre las dos secciones es explícita.
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	ref, err := base.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}
	path := writeUserCatalog(t, `
models:
  - id: qwen3-embed-0.6b
    tier: light
    specs:
      default_dims: 32
    files:
      - dest: model.onnx
        sha256: "abc123"
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	m, err := got.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}
	if m.Tier != ref.Tier {
		t.Errorf("the models section changed the tier: %q", m.Tier)
	}
	if m.Specs.DefaultDims != ref.Specs.DefaultDims {
		t.Errorf("the models section changed the dims: %d", m.Specs.DefaultDims)
	}
	var pinned bool
	for _, f := range m.Files {
		if f.Dest == "model.onnx" {
			pinned = true
			if f.SHA256 != "abc123" {
				t.Fatalf("the pin was not applied: %+v", f)
			}
		}
	}
	if !pinned {
		t.Fatal("model.onnx not found in the merged entry")
	}
}

func TestLoadFileWarnsWhenMetadataIsIgnored(t *testing.T) {
	// Un cambio de metadata en la sección `models:` se sigue descartando
	// (una copia obsoleta del catálogo no debe resucitar tiers viejos), pero
	// ya no en silencio: el aviso dice qué usar.
	path := writeUserCatalog(t, `
models:
  - id: qwen3-embed-0.6b
    tier: light
`)
	var err error
	out := captureStderr(t, func() {
		_, err = LoadFile(path)
	})
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if !strings.Contains(out, "qwen3-embed-0.6b") {
		t.Fatalf("the warning must name the model, got %q", out)
	}
	if !strings.Contains(out, "overrides") {
		t.Fatalf("the warning must point to the overrides section, got %q", out)
	}
}
