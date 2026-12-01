package chunk

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Below-Z3R0/argos/internal/parse"
)

// Tests de la pasada de regresion con contexto cero (2026-11-19).
//
// Estos tests AFIRMAN EL COMPORTAMIENTO ACTUAL de los bugs documentados en
// bugs.md (B-11 a B-16). No afirman el comportamiento deseado: cuando alguien
// corrija el bug, estos tests tienen que fallar a proposito. Por eso llevan
// el prefijo TestCharacterization_.
//
// Cuando un bug se corrige su test NO se borra: se invierte la asercion y
// pierde el prefijo TestCharacterization_.
//
// B-11 ya esta corregido (2026-11-23): sus dos tests quedaron invertidos.

func repWords(n int) string {
	b := &strings.Builder{}
	for i := 0; i < n; i++ {
		b.WriteString("w ")
	}
	return strings.TrimSpace(b.String())
}

// B-11: el overlap se reinyecta al chunk siguiente SIN volver a contrastarlo
// con el presupuesto. El chunk resultante excede MaxTokens.
func TestOverlapNeverPushesTheChunkOverMaxTokens(t *testing.T) {
	// El caso que empujaba el chunk a 121 tokens con MaxTokens = 100.
	body := repWords(20) + "\n\n" + repWords(20) + "\n\n" + repWords(80)
	doc := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{body}},
	}}
	s := Splitter{Counter: words, MaxTokens: 100, Overlap: 40, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(doc)
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if c.Tokens > 100 {
			t.Fatalf("chunk %d has %d tokens, MaxTokens is 100", i, c.Tokens)
		}
	}
}

// B-11: lo mismo con los defaults de produccion (chunking 800/500/120): el
// chunk que recibia el overlap medía 821 tokens con MaxTokens = 800.
func TestOverlapNeverPushesTheChunkOverMaxTokensWithProdDefaults(t *testing.T) {
	body := repWords(60) + "\n\n" + repWords(60) + "\n\n" + repWords(700)
	doc := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{body}},
	}}
	s := Splitter{Counter: words, MaxTokens: 800, MinTokens: 500, Overlap: 120,
		Namespace: uuid.NameSpaceURL}
	chunks := s.Split(doc)
	if len(chunks) < 2 {
		t.Fatalf("expected at least 2 chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if c.Tokens > 800 {
			t.Fatalf("chunk %d has %d tokens, MaxTokens is 800", i, c.Tokens)
		}
	}
}

// B-12: el chunk fusionado se mide contra el conteo real del texto
// concatenado y lleva UN solo encabezado: el del camino comun de las dos
// secciones. Antes excedia MaxTokens y traia dos encabezados.
func TestMergedChunkFitsTheBudgetWithASingleHeader(t *testing.T) {
	runes := func(t string) int { return len([]rune(t)) }
	body := strings.Repeat("x", 47) // + "A\n\n" = 50 runas
	doc := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{body}},
		{Level: 1, Heading: "A", Path: "A", Lines: []string{body}},
	}}
	s := Splitter{Counter: runes, MaxTokens: 100, MinTokens: 60, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(doc)
	if len(chunks) != 1 {
		t.Fatalf("expected one merged chunk, got %d", len(chunks))
	}
	if chunks[0].Tokens > 100 {
		t.Fatalf("the merged chunk has %d tokens, MaxTokens is 100", chunks[0].Tokens)
	}
	if n := strings.Count(chunks[0].Text, "A\n\n"); n != 1 {
		t.Fatalf("headers in the merged text = %d, want 1: %q", n, chunks[0].Text)
	}
}

// B-13: los separadores "\n\n" entre piezas cuentan contra el presupuesto:
// el presupuesto es el del texto unido, no la suma de los conteos por pieza.
func TestSeparatorsAreBudgeted(t *testing.T) {
	runes := func(t string) int { return len([]rune(t)) }
	body := strings.Repeat(repWords(5)+"\n\n", 10)
	doc := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{body}},
	}}
	s := Splitter{Counter: runes, MaxTokens: 60, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(doc)
	if len(chunks) == 0 {
		t.Fatal("expected chunks")
	}
	for i, c := range chunks {
		if c.Tokens > 60 {
			t.Fatalf("chunk %d has %d tokens, MaxTokens is 60", i, c.Tokens)
		}
	}
	// Los diez parrafos entran: ningun texto se pierde por el recorte.
	var words int
	for _, c := range chunks {
		words += strings.Count(c.Text, "w")
	}
	if words != 50 {
		t.Fatalf("words = %d, want 50", words)
	}
}

// B-14: cutRunes no parte un cluster de grafemas: el emoji que el usuario ve
// existe entero en algun chunk del indice.
func TestCutRunesKeepsGraphemeClustersIntact(t *testing.T) {
	runes := func(t string) int { return len([]rune(t)) }
	family := "\U0001F468‍\U0001F469‍\U0001F467"
	doc := parse.Document{Rel: "d.md", Title: "", Sections: []parse.Section{
		{Level: 0, Path: "", Lines: []string{family + strings.Repeat("x", 40)}},
	}}
	s := Splitter{Counter: runes, MaxTokens: 4, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(doc)
	if len(chunks) == 0 {
		t.Fatal("expected chunks")
	}
	found := false
	for i, c := range chunks {
		if strings.Contains(c.Text, family) {
			found = true
		}
		// Un ZWJ suelto es un cluster roto: el texto indexado ya no es el
		// texto del documento.
		if strings.Contains(c.Text, "‍") && !strings.Contains(c.Text, family) {
			t.Fatalf("chunk %d has a dangling ZWJ: %q", i, c.Text)
		}
	}
	if !found {
		t.Fatalf("the emoji family was split across chunks: %q", chunks[0].Text)
	}
}

// B-15: con MaxTokens < 20 el encabezado se descuenta igual del presupuesto:
// el piso de 20 y el recorte posterior lo borraban.
func TestSmallMaxTokensStillDiscountsTheHeader(t *testing.T) {
	doc := parse.Document{Rel: "d.md", Title: "Encabezado Larga", Sections: []parse.Section{
		{Level: 1, Heading: "Encabezado Larga", Path: "Encabezado Larga",
			Lines: []string{strings.Repeat("cuerpo ", 50)}},
	}}
	s := Splitter{Counter: words, MaxTokens: 10, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(doc)
	if len(chunks) == 0 {
		t.Fatal("expected chunks")
	}
	for i, c := range chunks {
		if c.Tokens > 10 {
			t.Fatalf("chunk %d has %d tokens, MaxTokens is 10", i, c.Tokens)
		}
	}
	// 2 del encabezado + 8 del cuerpo.
	if chunks[0].Tokens != 10 {
		t.Fatalf("tokens = %d, want 10", chunks[0].Tokens)
	}
}

// B-16: con el encabezado descontado siempre (B-15), la rama
// `budget > s.MaxTokens` solo se alcanza con un contador patologico: con un
// contador normal el presupuesto del cuerpo nunca pasa el tope.
func TestBudgetClampIsUnreachableWithANormalCounter(t *testing.T) {
	doc := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{repWords(50)}},
	}}
	s := Splitter{Counter: words, MaxTokens: 10, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(doc)
	if len(chunks) == 0 {
		t.Fatal("expected chunks")
	}
	for i, c := range chunks {
		if c.Tokens > 10 {
			t.Fatalf("chunk %d has %d tokens, MaxTokens is 10", i, c.Tokens)
		}
	}
	// 1 del encabezado + 9 del cuerpo.
	if chunks[0].Tokens != 10 {
		t.Fatalf("tokens = %d, want 10", chunks[0].Tokens)
	}
}
