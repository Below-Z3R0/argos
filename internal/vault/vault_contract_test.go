package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- helpers ---------------------------------------------------------------

func writeFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func link(t *testing.T, target, linkPath string) {
	t.Helper()
	if err := os.Symlink(target, linkPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func rels(files []File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Rel
	}
	return out
}

func has(files []File, rel string) bool {
	for _, f := range files {
		if f.Rel == rel {
			return true
		}
	}
	return false
}

// --- roots and errors ------------------------------------------------------

func TestWalkMissingRootReturnsError(t *testing.T) {
	_, err := Walk(filepath.Join(t.TempDir(), "nope"), DefaultOptions())
	if err == nil {
		t.Fatal("expected an error for a missing root")
	}
	if !strings.Contains(err.Error(), "vault:") {
		t.Fatalf("error is not prefixed with the package name: %v", err)
	}
}

func TestWalkRootThatIsAFileReturnsError(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, "a.md", "x")
	_, err := Walk(p, DefaultOptions())
	if err == nil {
		t.Fatal("expected an error when the root is not a directory")
	}
	if !strings.Contains(err.Error(), "root is not a directory") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// --- the File contract -----------------------------------------------------

func TestWalkFileFields(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, "sub/doc.MD", "hello")
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("got %v", rels(files))
	}
	f := files[0]
	if f.Path != p {
		t.Fatalf("path %q, want %q", f.Path, p)
	}
	if f.Rel != "sub/doc.MD" {
		t.Fatalf("rel %q, want %q (case is preserved)", f.Rel, "sub/doc.MD")
	}
	if f.Ext != ".md" {
		t.Fatalf("ext %q, want .md (lowercased)", f.Ext)
	}
	if f.Size != int64(len("hello")) {
		t.Fatalf("size %d", f.Size)
	}
	if f.MTime != st.ModTime().Unix() {
		t.Fatalf("mtime %d, want %d", f.MTime, st.ModTime().Unix())
	}
	if !filepath.IsAbs(f.Path) {
		t.Fatalf("path %q is not absolute", f.Path)
	}
}

// --- symlinks --------------------------------------------------------------

func TestWalkSkipsSymlinksAndDoesNotLoop(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "real.md", "x")
	writeFile(t, root, "dir/inner.md", "x")
	link(t, "real.md", filepath.Join(root, "link-to-file.md"))
	link(t, "dir", filepath.Join(root, "link-to-dir"))
	// A symlink loop: a -> b -> a.
	link(t, "b", filepath.Join(root, "a"))
	link(t, "a", filepath.Join(root, "b"))

	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatalf("a symlink loop must not fail the walk: %v", err)
	}
	for _, f := range files {
		if strings.HasPrefix(f.Rel, "link-to") || f.Rel == "a" || f.Rel == "b" {
			t.Fatalf("symlink leaked into the result: %v", rels(files))
		}
	}
	if !has(files, "real.md") || !has(files, "dir/inner.md") {
		t.Fatalf("regular files must survive: %v", rels(files))
	}
}

func TestWalkFollowsASymlinkedRoot(t *testing.T) {
	real := t.TempDir()
	writeFile(t, real, "a.md", "x")
	root := filepath.Join(t.TempDir(), "vault-link")
	link(t, real, root)

	// WalkDir does not follow symlinks, so the root itself has to be resolved.
	// Before that, a vault mounted through a link yielded zero documents and no
	// error: the index came out empty and nobody knew why.
	for _, r := range []string{root, root + string(filepath.Separator)} {
		files, err := Walk(r, DefaultOptions())
		if err != nil {
			t.Fatalf("Walk(%q): %v", r, err)
		}
		if len(files) != 1 || files[0].Rel != "a.md" {
			t.Fatalf("Walk(%q) = %v, want a.md", r, rels(files))
		}
	}
}

// --- hidden files, hidden dirs, .gitignore ---------------------------------

func TestWalkDefaultDoesNotExcludeArbitraryHiddenDirs(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".cache/c.md", "x")
	writeFile(t, root, ".git/g.md", "x")
	writeFile(t, root, ".obsidian/o.md", "x")
	writeFile(t, root, "node_modules/n.md", "x")

	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !has(files, ".cache/c.md") {
		t.Fatalf("hidden dir not in ExcludeDirs must be walked: %v", rels(files))
	}
	for _, skip := range []string{".git/g.md", ".obsidian/o.md", "node_modules/n.md"} {
		if has(files, skip) {
			t.Fatalf("%s should be excluded by default: %v", skip, rels(files))
		}
	}
}

func TestWalkIncludesHiddenFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".notas.md", "x")
	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !has(files, ".notas.md") {
		t.Fatalf("hidden file must be walked: %v", rels(files))
	}
}

func TestWalkIgnoresGitignore(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".gitignore", "b.md\nignored/\n")
	writeFile(t, root, "b.md", "x")
	writeFile(t, root, "ignored/c.md", "x")

	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !has(files, "b.md") || !has(files, "ignored/c.md") {
		t.Fatalf(".gitignore must not filter the walk: %v", rels(files))
	}
}

func TestWalkFileWithoutExtension(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "README", "x")

	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("a file without extension must not pass the default filter: %v", rels(files))
	}

	opts := DefaultOptions()
	opts.Include = nil
	files, err = Walk(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !has(files, "README") {
		t.Fatalf("an empty Include means every extension: %v", rels(files))
	}
}

// --- directories ------------------------------------------------------------

func TestWalkExcludeDirsMatchesBaseNameAtAnyDepth(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "build/a.md", "x")
	writeFile(t, root, "x/y/build/b.md", "x")
	writeFile(t, root, "buildings/c.md", "x")

	opts := DefaultOptions()
	opts.ExcludeDirs = []string{"build"}
	files, err := Walk(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if has(files, "build/a.md") || has(files, "x/y/build/b.md") {
		t.Fatalf("excluded dir matched at any depth: %v", rels(files))
	}
	if !has(files, "buildings/c.md") {
		t.Fatalf("ExcludeDirs matches the whole base name: %v", rels(files))
	}
}

func TestWalkDoesNotSkipTheRootItself(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "node_modules")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "a.md", "x")

	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !has(files, "a.md") {
		t.Fatalf("the root is never skipped by ExcludeDirs: %v", rels(files))
	}
}

func TestWalkTrimsAndDropsEmptyExcludeDirs(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "build/a.md", "x")
	writeFile(t, root, "keep/b.md", "x")

	opts := DefaultOptions()
	opts.ExcludeDirs = []string{"", "  build  "}
	files, err := Walk(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if has(files, "build/a.md") {
		t.Fatalf("ExcludeDirs entries are trimmed: %v", rels(files))
	}
	if !has(files, "keep/b.md") {
		t.Fatalf("unexpected loss: %v", rels(files))
	}
}

// --- size -------------------------------------------------------------------

func TestWalkMaxSize(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "small.md", "12345")
	writeFile(t, root, "big.md", "1234567890")

	opts := DefaultOptions()
	opts.MaxSize = 5
	files, err := Walk(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if has(files, "big.md") {
		t.Fatalf("file over MaxSize must be skipped: %v", rels(files))
	}
	if !has(files, "small.md") {
		t.Fatalf("a file of exactly MaxSize must be kept: %v", rels(files))
	}

	opts.MaxSize = 0
	files, err = Walk(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !has(files, "big.md") {
		t.Fatalf("MaxSize 0 means no limit: %v", rels(files))
	}
}

// --- ordering and filters ---------------------------------------------------

func TestWalkResultsAreSortedByRel(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"z.md", "m.md", "a/b.md", "a.md"} {
		writeFile(t, root, n, "x")
	}
	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	got := rels(files)
	want := []string{"a.md", "a/b.md", "m.md", "z.md"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestWalkIncludeDropsEmptyEntries(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.md", "x")
	writeFile(t, root, "b.txt", "x")

	opts := DefaultOptions()
	opts.Include = []string{"", "md"}
	files, err := Walk(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !has(files, "a.md") {
		t.Fatalf("md must be included: %v", rels(files))
	}
	if has(files, "b.txt") {
		t.Fatalf("empty entries must not mean 'all': %v", rels(files))
	}
}

// --- permissions ------------------------------------------------------------

func TestWalkSkipsSubtreeWithoutPermissions(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: a 0000 directory is still readable")
	}
	root := t.TempDir()
	writeFile(t, root, "ok.md", "x")
	locked := filepath.Join(root, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, locked, "hidden.md", "x")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatalf("a permission error must not abort the walk: %v", err)
	}
	if !has(files, "ok.md") {
		t.Fatalf("the readable part of the tree must survive: %v", rels(files))
	}
	if has(files, "locked/hidden.md") {
		t.Fatalf("the unreadable subtree must be skipped: %v", rels(files))
	}
}

func TestWalkWithUnreadableRootIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: a 0000 directory is still readable")
	}
	root := filepath.Join(t.TempDir(), "vault")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "a.md", "x")
	if err := os.Chmod(root, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })

	// Zero files with no error is the shape of a silent failure: the caller
	// cannot tell "empty vault" from "could not read it".
	files, err := Walk(root, DefaultOptions())
	if err == nil {
		t.Fatalf("an unreadable root must report an error, got %d files", len(files))
	}
	if len(files) != 0 {
		t.Fatalf("an unreadable root yields no files: %v", rels(files))
	}
}

func TestWalkAbortsOnANonPermissionError(t *testing.T) {
	root := t.TempDir()
	// A path longer than PATH_MAX: creating it needs a relative chdir, because
	// mkdir with an absolute long path fails with ENAMETOOLONG itself.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	name := strings.Repeat("d", 200)
	for i := 0; i < 40; i++ {
		if err := os.Mkdir(name, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Chdir(name); err != nil {
			t.Fatalf("chdir: %v", err)
		}
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}

	files, err := Walk(root, DefaultOptions())
	if err == nil {
		t.Skip("the filesystem accepts paths this long: the error path cannot be triggered")
	}
	if files != nil {
		t.Fatalf("a failed walk must not return files: %v", rels(files))
	}
	t.Logf("walk error: %v", err)
}

func TestWalkListsFilesItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: a 0000 file is still readable")
	}
	root := t.TempDir()
	p := writeFile(t, root, "secret.md", "x")
	if err := os.Chmod(p, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o644) })

	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !has(files, "secret.md") {
		t.Fatalf("Walk does not read content, it must still list the file: %v", rels(files))
	}
}

// --- NormalizeExt -----------------------------------------------------------

func TestNormalizeExtCases(t *testing.T) {
	cases := map[string]string{
		"md":      ".md",
		".MD":     ".md",
		"":        "",
		" .Pdf ":  ".pdf",
		"MD":      ".md",
		".md":     ".md",
		"pdf":     ".pdf",
		"\t.md\n": ".md",
	}
	for in, want := range cases {
		if got := NormalizeExt(in); got != want {
			t.Fatalf("%q -> %q, want %q", in, got, want)
		}
	}
}

// --- Summarize --------------------------------------------------------------

func TestSummarizeEmpty(t *testing.T) {
	s := Summarize(nil)
	if s.Total != 0 || s.Bytes != 0 {
		t.Fatalf("total %d bytes %d", s.Total, s.Bytes)
	}
	if s.ByExt == nil {
		t.Fatal("ByExt must be an initialized map, not nil")
	}
	if len(s.ByExt) != 0 {
		t.Fatalf("ByExt %v", s.ByExt)
	}
}

func TestSummarizeGroupsByExt(t *testing.T) {
	s := Summarize([]File{
		{Ext: ".md", Size: 1},
		{Ext: ".pdf", Size: 2},
		{Ext: ".md", Size: 3},
		{Ext: "", Size: 4},
	})
	if s.Total != 4 {
		t.Fatalf("total %d", s.Total)
	}
	if s.Bytes != 10 {
		t.Fatalf("bytes %d", s.Bytes)
	}
	if s.ByExt[".md"].Files != 2 || s.ByExt[".md"].Bytes != 4 {
		t.Fatalf("md %+v", s.ByExt[".md"])
	}
	if s.ByExt[".pdf"].Files != 1 || s.ByExt[".pdf"].Bytes != 2 {
		t.Fatalf("pdf %+v", s.ByExt[".pdf"])
	}
	// The extensionless files have an explicit label: the empty key used to
	// show up as a row with a blank type.
	if s.ByExt[ExtNone].Files != 1 || s.ByExt[ExtNone].Bytes != 4 {
		t.Fatalf("extensionless %+v", s.ByExt[ExtNone])
	}
	if _, ok := s.ByExt[""]; ok {
		t.Fatalf("the empty key must not be used: %+v", s.ByExt)
	}
}

// --- Hash -------------------------------------------------------------------

func TestHashKnownVector(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, "a.md", "abc")
	got, err := Hash(p)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte("abc"))
	if got != hex.EncodeToString(want[:]) {
		t.Fatalf("hash %q, want %q", got, hex.EncodeToString(want[:]))
	}
	if len(got) != 64 {
		t.Fatalf("hash must be 64 hex chars, got %d", len(got))
	}
}

func TestHashEmptyFile(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, "empty.md", "")
	got, err := Hash(p)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(nil)
	if got != hex.EncodeToString(want[:]) {
		t.Fatalf("hash %q, want the sha256 of the empty string", got)
	}
}

func TestHashIsStableAcrossCalls(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, "a.md", "same content")
	first, err := Hash(p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		again, err := Hash(p)
		if err != nil {
			t.Fatal(err)
		}
		if again != first {
			t.Fatalf("hash is not stable: %q vs %q", again, first)
		}
	}
}

func TestHashDependsOnContentOnly(t *testing.T) {
	root := t.TempDir()
	a := writeFile(t, root, "a.md", "same content")
	b := writeFile(t, root, "nested/b.md", "same content")
	ha, err := Hash(a)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := Hash(b)
	if err != nil {
		t.Fatal(err)
	}
	if ha != hb {
		t.Fatalf("the path must not take part in the hash: %q vs %q", ha, hb)
	}

	// Touching the file changes mtime but not content: the hash must not move.
	st, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(a, st.ModTime().Add(3600), st.ModTime().Add(3600)); err != nil {
		t.Fatal(err)
	}
	ha2, err := Hash(a)
	if err != nil {
		t.Fatal(err)
	}
	if ha2 != ha {
		t.Fatalf("mtime must not take part in the hash: %q vs %q", ha2, ha)
	}

	// Changing the content must change the hash.
	if err := os.WriteFile(a, []byte("other content"), 0o644); err != nil {
		t.Fatal(err)
	}
	ha3, err := Hash(a)
	if err != nil {
		t.Fatal(err)
	}
	if ha3 == ha {
		t.Fatal("a content change must change the hash")
	}
}

func TestHashMissingFileReturnsError(t *testing.T) {
	got, err := Hash(filepath.Join(t.TempDir(), "nope.md"))
	if err == nil {
		t.Fatal("expected an error")
	}
	if got != "" {
		t.Fatalf("hash must be empty on error, got %q", got)
	}
}

func TestHashOnADirectoryReturnsError(t *testing.T) {
	root := t.TempDir()
	got, err := Hash(root)
	if err == nil {
		t.Fatalf("expected an error hashing a directory, got %q", got)
	}
	if got != "" {
		t.Fatalf("hash must be empty on error, got %q", got)
	}
}
