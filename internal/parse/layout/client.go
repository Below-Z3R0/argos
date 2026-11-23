// Package layout talks to a docling-serve instance for PDFs that need layout
// analysis or OCR. It is optional: without the sidecar the pipeline falls back
// to pdftotext and marks the file.
package layout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ErrUnavailable means docling-serve is not reachable: the process is down,
// the port is closed or the host does not resolve.
var ErrUnavailable = errors.New("layout: docling unavailable")

// ErrTimeout means docling-serve did not answer within the budget.
var ErrTimeout = errors.New("layout: docling timed out")

// DefaultTimeout is the budget of one conversion. Ten minutes per file is
// a value thought for a single process, not for a batch inside an indexer:
// a docling that does not answer blocks the index for that long (BUG-10).
const DefaultTimeout = 5 * time.Minute

// Client converts files through docling-serve.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	// Timeout is the budget of one conversion. Zero means DefaultTimeout.
	Timeout time.Duration
}

// New returns a client for a docling-serve base URL (http://host:5001).
func New(baseURL string) *Client {
	return &Client{
		BaseURL: strings.TrimSuffix(baseURL, "/"),
		HTTP:    &http.Client{Timeout: DefaultTimeout},
		Timeout: DefaultTimeout,
	}
}

// Convert uploads a file and returns Markdown with the document structure.
func (c *Client) Convert(ctx context.Context, path string) (string, error) {
	if c.BaseURL == "" {
		return "", fmt.Errorf("layout: no docling URL configured")
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("files", filepath.Base(path))
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(part, f); err != nil {
		return "", err
	}
	for k, v := range map[string]string{
		"to_formats":        "md",
		"do_ocr":            "true",
		"table_mode":        "fast",
		"image_export_mode": "placeholder",
	} {
		if err := mw.WriteField(k, v); err != nil {
			return "", err
		}
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/convert/file", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json, text/markdown")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", classifyError(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("layout: docling returned %s: %s", resp.Status, truncate(string(raw), 200))
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "markdown") || strings.Contains(resp.Header.Get("Content-Type"), "text/plain") {
		return string(raw), nil
	}

	// The JSON shape has changed across versions; accept the documented
	// document.md_content and a top-level md_content.
	var payload struct {
		Document struct {
			MDContent string `json:"md_content"`
		} `json:"document"`
		MDContent string `json:"md_content"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", fmt.Errorf("layout: unexpected response: %w", err)
	}
	if payload.Document.MDContent != "" {
		return payload.Document.MDContent, nil
	}
	if payload.MDContent != "" {
		return payload.MDContent, nil
	}
	return "", fmt.Errorf("layout: response has no markdown content")
}

// classifyError tells a docling that is down from one that is slow. The
// indexer discards this error, so without the distinction a sidecar that
// fell leaves a corpus silently incomplete (BUG-11).
func classifyError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	for _, errno := range []error{
		syscall.ECONNREFUSED,
		syscall.ECONNRESET,
		syscall.EHOSTUNREACH,
		syscall.ENETUNREACH,
	} {
		if errors.Is(err, errno) {
			return fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
	}
	return fmt.Errorf("layout: %w", err)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
