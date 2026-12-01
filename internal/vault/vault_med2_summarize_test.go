package vault

import "testing"

// `File.Ext` es "" para un archivo sin extensión y `Summary.ByExt` lo
// indexaba bajo la clave "": en el resumen del CLI eso aparece como una fila
// con tipo vacío, indistinguible de un archivo con extensión.
//
// Este test documenta el bug: la aserción está invertida, el resumen usa una
// etiqueta explícita para "sin extensión".
func TestSummarizeLabelsTheFilesWithoutExtension(t *testing.T) {
	const withoutExt = ExtNone

	s := Summarize([]File{
		{Ext: ".md", Size: 1},
		{Ext: "", Size: 4},
		{Ext: ".", Size: 2},
	})

	if s.ByExt[withoutExt].Files != 1 || s.ByExt[withoutExt].Bytes != 4 {
		t.Fatalf("the extensionless files must be grouped under %q: %+v", withoutExt, s.ByExt[withoutExt])
	}
	if _, ok := s.ByExt[""]; ok {
		t.Fatalf("the empty key must not be used: the extensionless files have their own label")
	}
	// Una extensión que es solo un punto ("notas.") no es "sin extensión": es
	// un caso aparte y tiene que quedar distinguible.
	if s.ByExt["."].Files != 1 {
		t.Fatalf("a dot extension is not an extensionless file: %+v", s.ByExt)
	}
}
