package chunk

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Below-Z3R0/argos/internal/parse"
)

// Tests de borde del modulo.
//
// Reutilizan el helper `words` de chunk_test.go (mismo paquete): el Counter de
// los tests es un conteo de palabras, determinista y sin modelo.
//
// Los que empiezan con "Characterization" NO afirman el comportamiento
// deseado: afirman el comportamiento ACTUAL. Pinan un bug conocido (bugs.md)
// para que la correccion future los haga fallar a proposito.

func TestSplitEmptyDocumentProducesNoChunks(t *testing.T) {
	s := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceURL}
	if got := s.Split(parse.Document{Rel: "vacio.md"}); len(got) != 0 {
		t.Fatalf("expected no chunks from an empty document, got %d", len(got))
	}
}

func TestSplitDocumentWithOnlyHeadingsProducesNoChunks(t *testing.T) {
	d := parse.Document{Rel: "solo.md", Title: "Solo", Sections: []parse.Section{
		{Level: 1, Heading: "Solo", Path: "Solo"},
		{Level: 2, Heading: "Sub", Path: "Solo > Sub"},
	}}
	s := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceURL}
	if got := s.Split(d); len(got) != 0 {
		t.Fatalf("headings without body must not produce chunks, got %d", len(got))
	}
}

func TestSplitKeepsNestedHeadingBreadcrumb(t *testing.T) {
	d := parse.Document{Rel: "anidado.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{"cuerpo de A"}},
		{Level: 2, Heading: "B", Path: "A > B", Lines: []string{"cuerpo de B"}},
		{Level: 3, Heading: "C", Path: "A > B > C", Lines: []string{"cuerpo de C"}},
	}}
	s := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) != 3 {
		t.Fatalf("expected one chunk per section, got %d", len(chunks))
	}
	want := []string{"A", "A > B", "A > B > C"}
	for i, c := range chunks {
		if c.Heading != want[i] {
			t.Errorf("chunk %d heading = %q, want %q", i, c.Heading, want[i])
		}
		body := "cuerpo de " + string(rune('A'+i))
		if !strings.Contains(c.Text, body) {
			t.Errorf("chunk %d lost its body: %q", i, c.Text)
		}
	}
	// El titulo se repite dentro del encabezado porque la ruta de seccion ya
	// arranca con el (bugs.md B-4).
	if !strings.HasPrefix(chunks[1].Text, "A > A > B") {
		t.Errorf("nested header = %q", chunks[1].Text)
	}
}

func TestSplitSingleCharacterDocument(t *testing.T) {
	d := parse.Document{Rel: "x.md", Title: "X", Sections: []parse.Section{
		{Level: 1, Heading: "X", Path: "X", Lines: []string{"a"}},
	}}
	s := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) != 1 {
		t.Fatalf("expected one chunk, got %d", len(chunks))
	}
	if chunks[0].Text != "X\n\na" {
		t.Fatalf("chunk text = %q", chunks[0].Text)
	}
	if chunks[0].Tokens != 2 {
		t.Fatalf("tokens = %d, want 2", chunks[0].Tokens)
	}
}

func TestSplitSingleBlankDocumentProducesNoChunks(t *testing.T) {
	// Un cuerpo de un solo caracter en blanco se recorta: no hay nada que
	// indexar (chunk.go:60).
	d := parse.Document{Rel: "x.md", Title: "X", Sections: []parse.Section{
		{Level: 1, Heading: "X", Path: "X", Lines: []string{" "}},
	}}
	s := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceURL}
	if got := s.Split(d); len(got) != 0 {
		t.Fatalf("expected no chunks, got %d", len(got))
	}
}

func TestSplitLongParagraphKeepsEveryWordInOrder(t *testing.T) {
	body := strings.Repeat("palabra ", 200) // 200 palabras, sin terminador
	d := parse.Document{Rel: "largo.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{body}},
	}}
	s := Splitter{Counter: words, MaxTokens: 60, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) < 4 {
		t.Fatalf("expected the paragraph to be split, got %d chunks", len(chunks))
	}
	var got []string
	for _, c := range chunks {
		got = append(got, strings.Fields(strings.TrimPrefix(c.Text, "A\n\n"))...)
	}
	if len(got) != 200 {
		t.Fatalf("lost words: got %d, want 200", len(got))
	}
	for i, w := range got {
		if w != "palabra" {
			t.Fatalf("word %d = %q", i, w)
		}
	}
}

func TestSplitMultibyteUnicodeIsNotCorrupted(t *testing.T) {
	body := "😀 emoji y 中文 テスト"
	d := parse.Document{Rel: "u.md", Title: "U", Sections: []parse.Section{
		{Level: 1, Heading: "U", Path: "U", Lines: []string{body}},
	}}
	s := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) != 1 {
		t.Fatalf("expected one chunk, got %d", len(chunks))
	}
	if chunks[0].Text != "U\n\n"+body {
		t.Fatalf("chunk text = %q", chunks[0].Text)
	}
	if strings.ContainsRune(chunks[0].Text, '�') {
		t.Fatalf("multibyte text was mangled: %q", chunks[0].Text)
	}
	// El encabezado "U" cuenta como una palabra mas.
	if chunks[0].Tokens != 6 {
		t.Fatalf("tokens = %d, want 6", chunks[0].Tokens)
	}
}

func TestCharacterization_CJKWithoutSpacesCountsAsOneToken(t *testing.T) {
	// 50 runas de CJK sin espacios. El conteo de palabras dice 1 token, asi
	// que el cuerpo entero entra en un chunk aunque el modelo lo veria como
	// ~50 tokens (bugs.md B-2).
	body := strings.Repeat("日本語のテキスト", 5)
	d := parse.Document{Rel: "cjk.md", Title: "U", Sections: []parse.Section{
		{Level: 1, Heading: "U", Path: "U", Lines: []string{body}},
	}}
	s := Splitter{Counter: words, MaxTokens: 20, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) != 1 {
		t.Fatalf("expected the CJK body to stay in one chunk, got %d", len(chunks))
	}
	if chunks[0].Tokens != 2 {
		t.Fatalf("tokens = %d, want 2", chunks[0].Tokens)
	}
	if !strings.Contains(chunks[0].Text, body) {
		t.Fatal("CJK body was not preserved")
	}
}

func TestChunkIDsAreStableAcrossRuns(t *testing.T) {
	// Dos parrafos identicos: el texto de los dos chunks es el mismo, asi que
	// el hash coincide y el contador de repeticion los separa. Los UUID
	// esperados estan fijados a mano (uuid v5 sobre rel#hash#repeticion).
	d := parse.Document{Rel: "notas/estables.md", Title: "Estables", Sections: []parse.Section{
		{Level: 1, Heading: "Estables", Path: "Estables",
			Lines: []string{"uno dos tres", "", "uno dos tres"}},
	}}
	s := Splitter{Counter: words, MaxTokens: 5, MinTokens: 0, Overlap: 0, Namespace: uuid.NameSpaceURL}
	want := []string{
		"e7d4b9f6-4be3-5ddd-918b-afb11bae517a",
		"f0393f0f-7728-5c9d-9e20-ae815a3153ed",
	}
	for run := 0; run < 2; run++ {
		chunks := s.Split(d)
		if len(chunks) != 2 {
			t.Fatalf("run %d: expected 2 chunks, got %d", run, len(chunks))
		}
		if chunks[0].Hash != chunks[1].Hash {
			t.Fatalf("run %d: identical text must share the hash", run)
		}
		for i, c := range chunks {
			if c.ID != want[i] {
				t.Fatalf("run %d: chunk %d id = %q, want %q", run, i, c.ID, want[i])
			}
		}
	}
}

func TestDefaultCounterCountsWords(t *testing.T) {
	d := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{"uno dos tres cuatro cinco"}},
	}}
	s := Splitter{MaxTokens: 100, Namespace: uuid.NameSpaceURL} // sin Counter
	chunks := s.Split(d)
	if len(chunks) != 1 {
		t.Fatalf("expected one chunk, got %d", len(chunks))
	}
	if chunks[0].Tokens != len(strings.Fields(chunks[0].Text)) {
		t.Fatalf("tokens = %d, want the word count %d", chunks[0].Tokens,
			len(strings.Fields(chunks[0].Text)))
	}
}

func TestDefaultMaxTokensIs480(t *testing.T) {
	body := strings.Repeat("palabra ", 1000)
	d := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{body}},
	}}
	s := Splitter{Counter: words, Namespace: uuid.NameSpaceURL} // MaxTokens = 0 → 480
	chunks := s.Split(d)
	if len(chunks) < 2 {
		t.Fatalf("expected the body to be split, got %d chunks", len(chunks))
	}
	for i, c := range chunks {
		if c.Tokens > 480 {
			t.Fatalf("chunk %d has %d tokens, over the default 480", i, c.Tokens)
		}
	}
}

func TestNegativeOverlapBehavesLikeZero(t *testing.T) {
	para := "uno dos tres cuatro cinco seis siete ocho nueve diez"
	d := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{para, para, para}},
	}}
	s := Splitter{Counter: words, MaxTokens: 25, Overlap: -5, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(chunks))
	}
	if strings.Contains(chunks[1].Text, para) {
		t.Fatal("a negative overlap must not repeat text")
	}
}

func TestMergeShortWithNothingToMerge(t *testing.T) {
	d := parse.Document{Rel: "d.md", Title: "V", Sections: []parse.Section{
		{Level: 1, Heading: "V", Path: "V", Lines: []string{"   "}},
	}}
	s := Splitter{Counter: words, MaxTokens: 100, MinTokens: 10, Namespace: uuid.NameSpaceURL}
	if got := s.Split(d); len(got) != 0 {
		t.Fatalf("expected no chunks, got %d", len(got))
	}
}

func TestHeaderIsEmptyWhenTitleAndPathAreEmpty(t *testing.T) {
	d := parse.Document{Rel: "d.md", Sections: []parse.Section{
		{Level: 0, Heading: "", Path: "", Lines: []string{"cuerpo suelto"}},
	}}
	s := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) != 1 {
		t.Fatalf("expected one chunk, got %d", len(chunks))
	}
	if !strings.HasPrefix(chunks[0].Text, "\n\n") {
		t.Fatalf("expected an empty header, got %q", chunks[0].Text)
	}
	if !strings.HasSuffix(chunks[0].Text, "cuerpo suelto") {
		t.Fatalf("body was lost: %q", chunks[0].Text)
	}
}

func TestOverlapIsDroppedWhenTheLastPieceDoesNotFit(t *testing.T) {
	para := "uno dos tres cuatro cinco seis siete ocho nueve diez"
	d := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{para, para, para}},
	}}
	s := Splitter{Counter: words, MaxTokens: 25, Overlap: 2, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(chunks))
	}
	if strings.Contains(chunks[1].Text, para) {
		t.Fatal("a piece bigger than the overlap budget must not be repeated")
	}
}

// B-15 (B-3a): un encabezado largo tampoco empuja el chunk por encima del
// tope: el presupuesto del cuerpo es el que queda despues del encabezado.
func TestLongHeaderNeverPushesTheChunkOverMaxTokens(t *testing.T) {
	path := strings.Repeat("palabra ", 12)
	body := strings.Repeat("cuerpo ", 30)
	d := parse.Document{Rel: "d.md", Title: path, Sections: []parse.Section{
		{Level: 1, Heading: path, Path: path, Lines: []string{body}},
	}}
	s := Splitter{Counter: words, MaxTokens: 25, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) == 0 {
		t.Fatal("expected chunks")
	}
	for i, c := range chunks {
		if c.Tokens > 25 {
			t.Fatalf("chunk %d has %d tokens, MaxTokens is 25", i, c.Tokens)
		}
	}
}

func TestChunkNeverExceedsMaxTokensWithARealisticCounter(t *testing.T) {
	// Con un contador que no es aditivo (runes) la pieza de palabras podía
	// pasarse del presupuesto y con ella el tope duro (bugs.md B-3). Ahora el
	// chequeo va antes de agregar la palabra y un token suelto demasiado largo
	// se corta por runas.
	runes := func(t string) int { return len([]rune(t)) }
	body := strings.Repeat("palabra ", 100)
	d := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{body}},
	}}
	s := Splitter{Counter: runes, MaxTokens: 60, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) < 2 {
		t.Fatalf("expected the body to be split, got %d chunks", len(chunks))
	}
	for i, c := range chunks {
		if c.Tokens > 60 {
			t.Fatalf("chunk %d has %d tokens, MaxTokens is 60", i, c.Tokens)
		}
	}
}

// Un solo token más largo que el presupuesto (una URL enorme, un base64) no se
// puede acomodar con palabras: se corta por runas para no romper el tope.
func TestSingleHugeTokenIsCutToFit(t *testing.T) {
	runes := func(t string) int { return len([]rune(t)) }
	huge := strings.Repeat("x", 500)
	d := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{huge}},
	}}
	s := Splitter{Counter: runes, MaxTokens: 60, Namespace: uuid.NameSpaceURL}
	for i, c := range s.Split(d) {
		if c.Tokens > 60 {
			t.Fatalf("chunk %d has %d tokens, MaxTokens is 60", i, c.Tokens)
		}
	}
}

// Un par de indicadores regionales es una bandera: el corte no la parte por la
// mitad, porque un cluster partido no es una bandera para nadie (bugs.md B-14).
func TestCutRunesKeepsTheFlagIntact(t *testing.T) {
	runes := func(t string) int { return len([]rune(t)) }
	flag := "\U0001F1E6\U0001F1F7" // AR
	d := parse.Document{Rel: "d.md", Title: "", Sections: []parse.Section{
		{Level: 0, Path: "", Lines: []string{flag + strings.Repeat("x", 40)}},
	}}
	s := Splitter{Counter: runes, MaxTokens: 3, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) == 0 {
		t.Fatal("expected chunks")
	}
	found := false
	for _, c := range chunks {
		if strings.Contains(c.Text, flag) {
			found = true
		}
	}
	if !found {
		t.Fatalf("the flag was split across chunks: %q", chunks[0].Text)
	}
}

// B-1: splitSentences no parte la frase despues de una abreviatura: la
// segunda mitad de la frase se queda sin sujeto.
func TestAbbreviationsDoNotSplitTheSentence(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"El Sr. Garcia dijo que si.", []string{"El Sr. Garcia dijo que si."}},
		{"El Dr. Smith fue a la oficina. Volvio temprano.",
			[]string{"El Dr. Smith fue a la oficina.", "Volvio temprano."}},
		{"Comemos pan, queso, etc. y despues dormimos.",
			[]string{"Comemos pan, queso, etc. y despues dormimos."}},
		{"Ver p.ej. el manual. Fin.",
			[]string{"Ver p.ej. el manual.", "Fin."}},
		{"Ver e.g. el manual. Fin.",
			[]string{"Ver e.g. el manual.", "Fin."}},
		{"Ver 5. Hola", []string{"Ver 5.", "Hola"}},
	}
	for _, c := range cases {
		got := splitSentences(c.in)
		if len(got) != len(c.want) {
			t.Fatalf("%q: sentences = %q, want %q", c.in, got, c.want)
		}
		for i := range c.want {
			if got[i] != c.want[i] {
				t.Fatalf("%q: sentence %d = %q, want %q", c.in, i, got[i], c.want[i])
			}
		}
	}
}

func TestMergedChunkHeadingIsTheCommonPath(t *testing.T) {
	// mergeShort (chunk.go:75) une el texto de la seccion siguiente pero
	// conservaba el Heading de la primera: el metadato `heading` del payload
	// quedaba desactualizado (bugs.md B-6). Ahora el Heading del chunk
	// fusionado es el camino comun de las dos secciones.
	ten := "uno dos tres cuatro cinco seis siete ocho nueve diez"
	d := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 2, Heading: "S1", Path: "A > S1", Lines: []string{ten}},
		{Level: 2, Heading: "S2", Path: "A > S2", Lines: []string{ten}},
	}}
	s := Splitter{Counter: words, MaxTokens: 100, MinTokens: 30, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) != 1 {
		t.Fatalf("expected one merged chunk, got %d", len(chunks))
	}
	if chunks[0].Heading != "A" {
		t.Fatalf("heading = %q, want the common path %q", chunks[0].Heading, "A")
	}
	// El texto fusionado conserva el cuerpo de la segunda seccion.
	if !strings.Contains(chunks[0].Text, ten) {
		t.Fatal("the merged text lost the second section")
	}
}

func TestChunkIDsChangeWithTheCutConfiguration(t *testing.T) {
	// El ID sale del texto, y el texto sale de como se corta: cambiar la
	// configuracion de corte cambia todos los IDs del documento (bugs.md B-7).
	d := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{"uno dos tres cuatro cinco seis siete ocho"}},
	}}
	wide := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceURL}.Split(d)
	narrow := Splitter{Counter: words, MaxTokens: 4, Namespace: uuid.NameSpaceURL}.Split(d)
	if len(wide) != 1 {
		t.Fatalf("expected one chunk with the wide cut, got %d", len(wide))
	}
	if len(narrow) <= len(wide) {
		t.Fatalf("expected the narrow cut to split, got %d chunks", len(narrow))
	}
	if wide[0].ID == narrow[0].ID {
		t.Fatal("a different cut must produce a different id")
	}
}

func TestChunkIDsDependOnTheNamespace(t *testing.T) {
	d := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{"uno dos tres"}},
	}}
	url := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceURL}.Split(d)
	dns := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceDNS}.Split(d)
	if url[0].ID == dns[0].ID {
		t.Fatal("the namespace is part of the id seed")
	}
}

func TestPackWithEmptyBodyProducesNoPieces(t *testing.T) {
	s := Splitter{Counter: words, MaxTokens: 100, Namespace: uuid.NameSpaceURL}
	if got := s.pack("A", ""); len(got) != 0 {
		t.Fatalf("expected no pieces from an empty body, got %v", got)
	}
}

func TestPackClampsBudgetAboveMaxTokens(t *testing.T) {
	// Rama defensiva: solo se alcanza con un Counter que devuelve un numero
	// negativo, cosa que ningun contador real hace (bugs.md B-5).
	negative := func(string) int { return -100 }
	d := parse.Document{Rel: "d.md", Title: "A", Sections: []parse.Section{
		{Level: 1, Heading: "A", Path: "A", Lines: []string{"cuerpo"}},
	}}
	s := Splitter{Counter: negative, MaxTokens: 10, Namespace: uuid.NameSpaceURL}
	chunks := s.Split(d)
	if len(chunks) != 1 {
		t.Fatalf("expected one chunk, got %d", len(chunks))
	}
}
