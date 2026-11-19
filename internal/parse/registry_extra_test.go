package parse

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fakeParser is a Parser that does not touch the disk, to cover the generic
// dispatch path of Registry.Parse (the one a real file never reaches).
type fakeParser struct {
	exts []string
	doc  Document
	err  error
}

func (f fakeParser) Extensions() []string { return f.exts }

func (f fakeParser) Parse(ctx context.Context, path, rel string) (Document, error) {
	return f.doc, f.err
}

func TestNormalizeExt(t *testing.T) {
	cases := map[string]string{
		"md":        ".md",
		".md":       ".md",
		".MD":       ".md",
		".MarkDown": ".markdown",
		"  .PdF  ":  ".pdf",
		"":          "",
		"   ":       "",
	}
	for in, want := range cases {
		if got := NormalizeExt(in); got != want {
			t.Errorf("NormalizeExt(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRegistryExtensionsAreSorted(t *testing.T) {
	exts := DefaultRegistry().Extensions()
	want := []string{".docx", ".epub", ".htm", ".html", ".markdown", ".md", ".pdf", ".text", ".txt"}
	if !reflect.DeepEqual(exts, want) {
		t.Fatalf("extensions = %v, want %v", exts, want)
	}
}

func TestRegistryLookupIsCaseInsensitive(t *testing.T) {
	reg := DefaultRegistry()
	for _, path := range []string{"/v/a.md", "/v/a.MD", "/v/a.Md", "/v/a.markdown"} {
		if _, ok := reg.Lookup(path); !ok {
			t.Errorf("%s should resolve", path)
		}
	}
	for _, path := range []string{"/v/a", "/v/Makefile", "/v/a.", "/v/.hidden"} {
		if _, ok := reg.Lookup(path); ok {
			t.Errorf("%s should not resolve", path)
		}
	}
}

func TestRegistryParseDispatchesToRegisteredParser(t *testing.T) {
	reg := NewRegistry()
	reg.Register(fakeParser{exts: []string{"xyz"}, doc: Document{Title: "fake", Rel: "a.xyz"}})
	doc, err := reg.Parse(context.Background(), "/tmp/a.xyz", "a.xyz")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "fake" {
		t.Fatalf("doc = %+v", doc)
	}
}

func TestRegistryParsePropagatesParserError(t *testing.T) {
	reg := NewRegistry()
	sentinel := errors.New("boom")
	reg.Register(fakeParser{exts: []string{"xyz"}, err: sentinel})
	_, err := reg.Parse(context.Background(), "/tmp/a.xyz", "a.xyz")
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
}

func TestRegistryParseUnknownExtension(t *testing.T) {
	_, err := NewRegistry().Parse(context.Background(), "/tmp/a.xyz", "a.xyz")
	if !errors.Is(err, ErrNoParser) {
		t.Fatalf("err = %v, want ErrNoParser", err)
	}
	if !strings.Contains(err.Error(), ".xyz") {
		t.Fatalf("error should name the extension: %v", err)
	}
}

func TestRegistryParseMissingFilePropagatesError(t *testing.T) {
	dir := t.TempDir()
	_, err := DefaultRegistry().Parse(context.Background(), filepath.Join(dir, "missing.md"), "missing.md")
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want a not-exist error", err)
	}
}

func TestSectionBody(t *testing.T) {
	s := Section{Lines: []string{"uno", "dos"}}
	if s.Body() != "uno\ndos" {
		t.Fatalf("body = %q", s.Body())
	}
}
