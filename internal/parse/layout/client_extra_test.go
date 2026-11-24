package layout

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestConvertSendsAllFormFields pins the request contract with docling-serve:
// the sidecar only does OCR and layout analysis when those fields arrive.
func TestConvertSendsAllFormFields(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			t.Error(err)
			return
		}
		got = map[string]string{}
		for k := range r.MultipartForm.Value {
			got[k] = r.FormValue(k)
		}
		if _, header, err := r.FormFile("files"); err != nil {
			t.Errorf("missing file part: %v", err)
		} else if header.Filename != "doc.pdf" {
			t.Errorf("filename = %q", header.Filename)
		}
		w.Header().Set("Content-Type", "text/markdown")
		io.WriteString(w, "# ok\n")
	}))
	defer srv.Close()

	if _, err := New(srv.URL).Convert(context.Background(), tempPDF(t)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"to_formats":        "md",
		"do_ocr":            "true",
		"table_mode":        "fast",
		"image_export_mode": "placeholder",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("field %s = %q, want %q", k, got[k], v)
		}
	}
}

func TestConvertTopLevelMDContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"md_content": "# Superior\n"})
	}))
	defer srv.Close()

	md, err := New(srv.URL).Convert(context.Background(), tempPDF(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md, "Superior") {
		t.Fatalf("md = %q", md)
	}
}

func TestConvertTextPlainBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "## Seccion\n")
	}))
	defer srv.Close()

	md, err := New(srv.URL).Convert(context.Background(), tempPDF(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md, "Seccion") {
		t.Fatalf("md = %q", md)
	}
}

func TestConvertJSONWithoutMarkdown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"document": map[string]string{"html_content": "<p>x</p>"}})
	}))
	defer srv.Close()

	_, err := New(srv.URL).Convert(context.Background(), tempPDF(t))
	if err == nil || !strings.Contains(err.Error(), "no markdown content") {
		t.Fatalf("err = %v", err)
	}
}

func TestConvertInvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, "{esto no es json")
	}))
	defer srv.Close()

	_, err := New(srv.URL).Convert(context.Background(), tempPDF(t))
	if err == nil || !strings.Contains(err.Error(), "unexpected response") {
		t.Fatalf("err = %v", err)
	}
}

func TestConvertErrorStatusIncludesBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()

	_, err := New(srv.URL).Convert(context.Background(), tempPDF(t))
	if err == nil || !strings.Contains(err.Error(), "502") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestConvertMissingFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()

	_, err := New(srv.URL).Convert(context.Background(), filepath.Join(t.TempDir(), "nope.pdf"))
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func TestConvertUnreachableServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // nobody is listening anymore

	_, err := New(url).Convert(context.Background(), tempPDF(t))
	if err == nil || !strings.Contains(err.Error(), "layout:") {
		t.Fatalf("err = %v", err)
	}
}

// TestConvertRespectsContextCancellation proves the request is bound to the
// caller's context: a cancelled context aborts the upload instead of hanging.
func TestConvertRespectsContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := New(srv.URL).Convert(ctx, tempPDF(t))
	if err == nil {
		t.Fatal("expected an error")
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("the request ignored the context: %v", elapsed)
	}
}

// TestConvertHasAClientTimeout pins that the client cannot hang forever: the
// default client has a non-zero timeout.
func TestConvertHasAClientTimeout(t *testing.T) {
	c := New("http://localhost:5001")
	if c.HTTP == nil {
		t.Fatal("the client has no http.Client")
	}
	if c.HTTP.Timeout <= 0 {
		t.Fatalf("timeout = %v, the client could hang forever", c.HTTP.Timeout)
	}
}

// BUG-10: the sidecar has a per-file budget, and it is not the timeout of
// the whole index: ten minutes per file blocks the index for hours.
func TestConvertUsesTheConfiguredTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
	}))
	defer srv.Close()

	c := New(srv.URL)
	c.Timeout = 100 * time.Millisecond
	c.HTTP.Timeout = 100 * time.Millisecond

	start := time.Now()
	_, err := c.Convert(context.Background(), tempPDF(t))
	if err == nil {
		t.Fatal("expected an error")
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("the request ignored the timeout: %v", elapsed)
	}
}

// BUG-10: the default budget is five minutes, not ten.
func TestDefaultTimeoutIsNotTenMinutes(t *testing.T) {
	c := New("http://localhost:5001")
	if c.Timeout != 5*time.Minute {
		t.Fatalf("timeout = %v, want 5m", c.Timeout)
	}
	if c.HTTP.Timeout != c.Timeout {
		t.Fatalf("http timeout = %v, want %v", c.HTTP.Timeout, c.Timeout)
	}
}

// BUG-11: a docling that is down is not a docling that is slow. The
// indexer needs to tell them apart to know whether the file can be
// retried later.
func TestConvertReportsAnUnreachableSidecar(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // nobody is listening anymore

	_, err := New(url).Convert(context.Background(), tempPDF(t))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

// BUG-11: a docling that does not answer within the budget is a timeout.
func TestConvertReportsATimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
	}))
	defer srv.Close()

	c := New(srv.URL)
	c.Timeout = 100 * time.Millisecond
	c.HTTP.Timeout = 100 * time.Millisecond

	_, err := c.Convert(context.Background(), tempPDF(t))
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
}

func TestNewTrimsTrailingSlash(t *testing.T) {
	if got := New("http://host:5001/").BaseURL; got != "http://host:5001" {
		t.Fatalf("base URL = %q", got)
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("hola", 10); got != "hola" {
		t.Fatalf("got %q", got)
	}
	if got := truncate("hola", 4); got != "hola" {
		t.Fatalf("got %q", got)
	}
	got := truncate("hola mundo", 4)
	if !strings.HasSuffix(got, "…") || len([]rune(got)) != 5 {
		t.Fatalf("got %q", got)
	}
}
