package parse

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	zpath "path"
	"sort"
	"strings"
)

// EPUB reads the XHTML chapters of an EPUB container.
//
// The order of the chapters is the spine of the OPF: chapter10.xhtml goes
// before chapter2.xhtml when the book says so (BUG-07). Without a readable
// spine the order falls back to the file names, which is enough for
// note-style EPUBs and does not fail the whole book.
type EPUB struct{}

// Extensions implements Parser.
func (EPUB) Extensions() []string { return []string{".epub"} }

// Parse implements Parser.
func (EPUB) Parse(ctx context.Context, path, rel string) (Document, error) {
	if err := ctx.Err(); err != nil {
		return Document{}, err
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return Document{}, err
	}
	defer zr.Close()

	var names []string
	for _, f := range zr.File {
		lower := strings.ToLower(f.Name)
		if strings.HasSuffix(lower, ".xhtml") || strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm") {
			names = append(names, f.Name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return Document{}, fmt.Errorf("epub %s: no XHTML chapters", rel)
	}
	names = spineOrder(zr, names)

	var sections []Section
	var chapterTitle string
	for _, name := range names {
		f, err := zr.Open(name)
		if err != nil {
			return Document{}, err
		}
		chapter, htmlTitle, err := sectionsFromHTML(f)
		f.Close()
		if err != nil {
			return Document{}, fmt.Errorf("epub %s: %s: %w", rel, name, err)
		}
		sections = append(sections, chapter...)
		if chapterTitle == "" {
			chapterTitle = htmlTitle
		}
	}

	title := strings.TrimSuffix(baseName(rel), extOf(rel))
	if len(sections) > 0 && sections[0].Heading != "" {
		title = sections[0].Heading
	} else if chapterTitle != "" {
		title = chapterTitle
	}
	return Document{Path: path, Rel: rel, Title: title, Meta: map[string]string{}, Sections: sections}, nil
}

// spineOrder returns the chapters in the order of the spine of the OPF. The
// chapters that the spine does not mention keep their alphabetical order,
// at the end.
func spineOrder(zr *zip.ReadCloser, names []string) []string {
	opf := opfPath(zr)
	if opf == "" {
		return names
	}
	raw, err := readFromZip(zr, opf)
	if err != nil {
		return names
	}
	var pkg struct {
		Manifest struct {
			Items []struct {
				ID   string `xml:"id,attr"`
				Href string `xml:"href,attr"`
			} `xml:"item"`
		} `xml:"manifest"`
		Spine struct {
			Items []struct {
				IDRef string `xml:"idref,attr"`
			} `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := xml.Unmarshal(raw, &pkg); err != nil {
		return names
	}
	hrefs := make(map[string]string, len(pkg.Manifest.Items))
	for _, item := range pkg.Manifest.Items {
		hrefs[item.ID] = item.Href
	}
	dir := zpath.Dir(opf)
	inSpine := make(map[string]bool, len(names))
	ordered := make([]string, 0, len(names))
	for _, ref := range pkg.Spine.Items {
		href, ok := hrefs[ref.IDRef]
		if !ok {
			continue
		}
		name := resolveHref(dir, href)
		if name == "" || inSpine[name] || !containsName(names, name) {
			continue
		}
		inSpine[name] = true
		ordered = append(ordered, name)
	}
	for _, name := range names {
		if !inSpine[name] {
			ordered = append(ordered, name)
		}
	}
	return ordered
}

// opfPath returns the path of the OPF inside the container.
func opfPath(zr *zip.ReadCloser) string {
	raw, err := readFromZip(zr, "META-INF/container.xml")
	if err != nil {
		return ""
	}
	var container struct {
		Rootfiles []struct {
			FullPath  string `xml:"full-path,attr"`
			MediaType string `xml:"media-type,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := xml.Unmarshal(raw, &container); err != nil {
		return ""
	}
	for _, rf := range container.Rootfiles {
		if rf.FullPath == "" {
			continue
		}
		if rf.MediaType == "" || strings.Contains(rf.MediaType, "oebps-package+xml") {
			return rf.FullPath
		}
	}
	return ""
}

// resolveHref turns the href of a manifest item into the name of the file
// inside the archive.
func resolveHref(dir, href string) string {
	if i := strings.IndexAny(href, "#?"); i >= 0 {
		href = href[:i]
	}
	if unescaped, err := url.PathUnescape(href); err == nil {
		href = unescaped
	}
	if href == "" {
		return ""
	}
	if dir == "." || dir == "" {
		return href
	}
	return zpath.Join(dir, href)
}

func readFromZip(zr *zip.ReadCloser, name string) ([]byte, error) {
	f, err := zr.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func containsName(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}
