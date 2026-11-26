package chunk

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/parse"
)

// Ataque adversarial al camino del documento: los bordes del corte.
//
// Cada test afirma UN comportamiento. Los marcados con BUG afirman el
// comportamiento DEFECTUOSO de hoy: cuando se arregle, hay que invertir el
// test (el mismo contrato que behaviour_test.go de internal/parse).

// wordsCounter cuenta palabras: el mismo contador que usan los tests
// preexistentes, para que los números sean comparables.
func wordsCounter(s string) int { return len(strings.Fields(s)) }

// TestMergedChunkAcrossUnrelatedSectionsCarriesOnlyTheFirstPath: una
// sección corta se fusiona con la SIGUIENTE aunque no tengan nada que ver,
// y el chunk fusionado dice ser de la primera.
func TestMergedChunkAcrossUnrelatedSectionsCarriesOnlyTheFirstPath(t *testing.T) {
	doc := parse.Document{
		Path:  "n.md",
		Rel:   "n.md",
		Title: "Doc",
		Sections: []parse.Section{
			{Level: 1, Heading: "A", Path: "A", Lines: []string{"una dos tres"}},
			{Level: 1, Heading: "B", Path: "B", Lines: []string{"cuatro cinco"}},
		},
	}
	s := Splitter{Counter: wordsCounter, MaxTokens: 480, MinTokens: 100}
	chunks := s.Split(doc)
	if len(chunks) != 1 {
		t.Fatalf("chunks %d: %+v", len(chunks), chunks)
	}
	c := chunks[0]
	// BUG: la fusión cruza el límite de la sección: el chunk lleva el texto
	// de "B" pero su Heading (y el campo "heading" del payload) dice "A".
	// Un filtro por heading deja de encontrar el contenido de "B" y un
	// lector del payload cree que es de "A". Cuando la fusión no cruce
	// secciones (o cuando el Heading sea el de la sección más cercana),
	// invertir este test.
	if c.Heading != "A" {
		t.Fatalf("heading %q", c.Heading)
	}
	if !strings.Contains(c.Text, "cuatro cinco") {
		t.Fatalf("text %q: the text of B was not merged", c.Text)
	}
	if !strings.HasPrefix(c.Text, "Doc > A") {
		t.Fatalf("text %q: the header does not name the section", c.Text)
	}
}

// TestAMergedChunkFromThePreambleLosesThePathOfTheSection: el preámbulo
// (nivel 0, sin miga) se fusiona con la primera sección real.
func TestAMergedChunkFromThePreambleLosesThePathOfTheSection(t *testing.T) {
	doc := parse.Document{
		Path:  "n.md",
		Rel:   "n.md",
		Title: "Doc",
		Sections: []parse.Section{
			{Level: 0, Heading: "", Path: "", Lines: []string{"preambulo"}},
			{Level: 1, Heading: "B", Path: "B", Lines: []string{"cuerpo"}},
		},
	}
	s := Splitter{Counter: wordsCounter, MaxTokens: 480, MinTokens: 100}
	chunks := s.Split(doc)
	if len(chunks) != 1 {
		t.Fatalf("chunks %d: %+v", len(chunks), chunks)
	}
	c := chunks[0]
	// BUG: la fusión con el preámbulo deja el Heading VACÍO: el payload
	// queda sin "heading" y el texto de la sección "B" ya no dice de
	// dónde salió. Cuando la fusión conserve la miga de la sección real,
	// invertir este test.
	if c.Heading != "" {
		t.Fatalf("heading %q", c.Heading)
	}
	if !strings.Contains(c.Text, "cuerpo") {
		t.Fatalf("text %q: the text of B was not merged", c.Text)
	}
}

// TestAHeadingWithTheBreadcrumbSeparatorIsAmbiguous: un heading que
// contiene el separador de la miga es indistinguible de dos niveles.
func TestAHeadingWithTheBreadcrumbSeparatorIsAmbiguous(t *testing.T) {
	doc := parse.Document{
		Path:  "n.md",
		Rel:   "n.md",
		Title: "Doc",
		Sections: []parse.Section{
			{Level: 1, Heading: "A > B", Path: "A > B", Lines: []string{"uno dos"}},
			{Level: 1, Heading: "A > C", Path: "A > C", Lines: []string{"tres cuatro"}},
		},
	}
	s := Splitter{Counter: wordsCounter, MaxTokens: 480, MinTokens: 100}
	chunks := s.Split(doc)
	if len(chunks) != 1 {
		t.Fatalf("chunks %d: %+v", len(chunks), chunks)
	}
	c := chunks[0]
	// BUG: la miga se arma con " > " y el texto de un heading puede
	// contener " > ": el camino comun de "A > B" y "A > C" es "A", que NO
	// es una sección del documento. El chunk queda con un encabezado
	// ("Doc > A") que no corresponde a ninguna sección real. Cuando la
	// miga no se confunda con el texto del heading, invertir este test.
	if c.Heading != "A" {
		t.Fatalf("heading %q", c.Heading)
	}
	if !strings.HasPrefix(c.Text, "Doc > A\n\n") {
		t.Fatalf("text %q: the header does not name the invented section", c.Text)
	}
}

// TestAnOverlapBiggerThanTheBudgetDoesNotOverflowTheChunk: un overlap mayor
// que el tope entero tiene que recortarse, no desbordar el chunk.
func TestAnOverlapBiggerThanTheBudgetDoesNotOverflowTheChunk(t *testing.T) {
	doc := parse.Document{
		Path:  "n.md",
		Rel:   "n.md",
		Title: "Doc",
		Sections: []parse.Section{
			{Level: 1, Heading: "A", Path: "A", Lines: []string{strings.Repeat("palabra ", 200)}},
		},
	}
	s := Splitter{Counter: wordsCounter, MaxTokens: 20, MinTokens: 0, Overlap: 1000}
	chunks := s.Split(doc)
	if len(chunks) < 2 {
		t.Fatalf("chunks %d: the body was not cut", len(chunks))
	}
	for _, c := range chunks {
		if c.Tokens > 20 {
			t.Fatalf("chunk with %d tokens exceeds MaxTokens: %q", c.Tokens, c.Text)
		}
	}
}

// TestAHundredThousandTokenBlockIsCutWithoutLosingAWord: un bloque de 100 k
// tokens tiene que quedar en muchos chunks, todos dentro del tope, y sin
// perder ni una palabra.
func TestAHundredThousandTokenBlockIsCutWithoutLosingAWord(t *testing.T) {
	words := make([]string, 0, 100000)
	for i := 0; i < 100000; i++ {
		words = append(words, fmt.Sprintf("w%d", i))
	}
	doc := parse.Document{
		Path:  "big.md",
		Rel:   "big.md",
		Title: "Grande",
		Sections: []parse.Section{
			{Level: 1, Heading: "G", Path: "G", Lines: []string{strings.Join(words, " ")}},
		},
	}
	s := Splitter{Counter: wordsCounter, MaxTokens: 100, MinTokens: 0}
	chunks := s.Split(doc)
	if len(chunks) < 100 {
		t.Fatalf("chunks %d: the block was not cut", len(chunks))
	}
	seen := make(map[string]bool, 100000)
	for _, c := range chunks {
		if c.Tokens > 100 {
			t.Fatalf("chunk with %d tokens exceeds MaxTokens", c.Tokens)
		}
		for _, w := range strings.Fields(c.Text) {
			seen[w] = true
		}
	}
	for i := 0; i < 100000; i++ {
		w := fmt.Sprintf("w%d", i)
		if !seen[w] {
			t.Fatalf("the word %q was lost by the cut", w)
		}
	}
}

// TestAMergeThatWouldExceedMaxTokensDoesNotHappen: un MinTokens mayor que el
// tope no puede fusionar: los chunks quedan como son.
func TestAMergeThatWouldExceedMaxTokensDoesNotHappen(t *testing.T) {
	doc := parse.Document{
		Path:  "n.md",
		Rel:   "n.md",
		Title: "Doc",
		Sections: []parse.Section{
			{Level: 1, Heading: "A", Path: "A", Lines: []string{"uno dos tres cuatro cinco seis siete ocho"}},
			{Level: 1, Heading: "B", Path: "B", Lines: []string{"nueve diez once doce trece catorce quince dieciseis"}},
		},
	}
	s := Splitter{Counter: wordsCounter, MaxTokens: 10, MinTokens: 1000}
	chunks := s.Split(doc)
	// El corte va primero: cada sección se parte en piezas de 10 tokens y
	// ninguna fusiona con la siguiente porque el resultado no entra.
	if len(chunks) != 4 {
		t.Fatalf("chunks %d: %+v", len(chunks), chunks)
	}
	for _, c := range chunks {
		if c.Tokens > 10 {
			t.Fatalf("chunk with %d tokens exceeds MaxTokens", c.Tokens)
		}
	}
}
