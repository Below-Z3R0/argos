package vault

import (
	"os"
	"strings"
	"testing"
)

// swapStatFile replaces the stat `Hash` uses and returns the function that
// restores it.
func swapStatFile(replacement func(string) (os.FileInfo, error)) func() {
	previous := statFile
	statFile = replacement
	return func() { statFile = previous }
}

// grownInfo is a file whose size grew: the file changed while it was read.
type grownInfo struct {
	os.FileInfo
	size int64
}

func (g grownInfo) Size() int64 { return g.size }

// `Hash` leía el archivo sin verificar nada: ni que fuera un archivo regular,
// ni que no hubiera cambiado mientras lo leía.
//
// Este test documenta el bug: la aserción está invertida, `Hash` rechaza lo
// que no es un archivo regular.
func TestHashRejectsWhatIsNotARegularFile(t *testing.T) {
	root := t.TempDir()
	_, err := Hash(root)
	if err == nil {
		t.Fatal("expected an error hashing a directory")
	}
	if !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("unexpected error: %v", err)
	}

	// Un device no es un archivo: hashearlo no describe ningún contenido.
	dev := os.DevNull
	if _, statErr := os.Stat(dev); statErr == nil {
		_, err = Hash(dev)
		if err == nil {
			t.Fatalf("expected an error hashing %s", dev)
		}
		if !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("unexpected error: %v", err)
		}
	}
}

// Si el archivo cambia mientras lo lee, el hash no describe ningún contenido
// real: el manifest guardaría un hash de un contenido y un tamaño de otro.
func TestHashFailsWhenTheFileChangesWhileItIsRead(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, "a.md", "content")

	// El segundo stat ve un archivo más grande: cambió mientras se leía.
	calls := 0
	t.Cleanup(swapStatFile(func(name string) (os.FileInfo, error) {
		info, err := os.Stat(name)
		if err != nil {
			return nil, err
		}
		calls++
		if calls == 1 {
			return info, nil
		}
		return grownInfo{FileInfo: info, size: info.Size() + 1}, nil
	}))

	_, err := Hash(p)
	if err == nil {
		t.Fatal("expected an error: the file changed while it was being hashed")
	}
	if !strings.Contains(err.Error(), "changed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// Y el caso normal: un archivo que no cambia se hashea sin error.
func TestHashSucceedsWhenTheFileDoesNotChange(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, "a.md", "content")
	got, err := Hash(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 64 {
		t.Fatalf("hash %q", got)
	}
}
