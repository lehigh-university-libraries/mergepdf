package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMixedManifest(t *testing.T) {
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 200, 100)), nil); err != nil {
		t.Fatal(err)
	}
	var uploaded atomic.Bool
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "test-token" {
			t.Errorf("missing authorization for %s", r.URL.Path)
		}
		switch {
		case r.URL.Path == "/node/123/book-manifest":
			fmt.Fprintf(w, `{"sequences":[{"canvases":[{"width":400,"height":200,"images":[{"resource":{"service":{"@id":%q}}}],"seeAlso":{"@id":%q,"format":"text/vnd.hocr+html"}},{"width":400,"height":200,"images":[{"resource":{"service":{"@id":%q}}}]}]}]}`, server.URL+"/image/1", server.URL+"/page.hocr", server.URL+"/image/2")
		case strings.HasPrefix(r.URL.Path, "/image/"):
			_, _ = w.Write(img.Bytes())
		case r.URL.Path == "/page.hocr":
			_, _ = io.WriteString(w, `<span class="ocrx_word" title="bbox 10 10 100 50">Scribe</span>`)
		case r.URL.Path == "/node/123":
			_, _ = io.WriteString(w, `{"title":[{"value":"Test (book)"}]}`)
		case r.URL.Path == "/term_from_term_name":
			_, _ = io.WriteString(w, `[{"tid":[{"value":42}]}]`)
		case r.URL.Path == "/node/123/media/document/42" && r.Method == http.MethodPut:
			if r.Header.Get("Content-Type") != "application/pdf" || !strings.Contains(r.Header.Get("Content-Location"), "/pc/123.pdf") {
				t.Error("incorrect upload headers")
			}
			body, _ := io.ReadAll(r.Body)
			if string(body) != "merged PDF" {
				t.Errorf("upload = %q", body)
			}
			uploaded.Store(true)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	node, _ := url.Parse(server.URL + "/node/123")
	var tessCalls, gsCalls atomic.Int32
	a := application{client: server.Client(), node: node, auth: "test-token", temp: t.TempDir(), scheme: "private", maxWidth: 2000}
	a.command = func(_ context.Context, input io.Reader, name string, args ...string) error {
		switch name {
		case "hocr2pdf":
			content, err := io.ReadAll(input)
			if err != nil || !bytes.Contains(content, []byte(`bbox 5 5 50 25`)) {
				return fmt.Errorf("hOCR not scaled: %q", content)
			}
			return os.WriteFile(args[3], []byte("%PDF hocr"), 0600)
		case "tesseract":
			tessCalls.Add(1)
			if !strings.HasSuffix(args[1], "img_1") {
				return fmt.Errorf("OCR called on wrong page")
			}
			return os.WriteFile(args[1]+".pdf", []byte("OCR PDF"), 0600)
		case "gs":
			gsCalls.Add(1)
			first, err := os.ReadFile(filepath.Join(a.temp, "img_0.pdf"))
			if err != nil || !bytes.HasPrefix(first, []byte("%PDF")) {
				return fmt.Errorf("hOCR page is not a PDF: %w", err)
			}
			if _, err := os.Stat(filepath.Join(a.temp, "img_1.pdf")); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(a.temp, "ocr.pdf"), []byte("merged PDF"), 0600)
		default:
			return fmt.Errorf("unexpected command: %s", name)
		}
	}
	if err := a.run(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	if tessCalls.Load() != 1 || gsCalls.Load() != 1 || !uploaded.Load() {
		t.Fatalf("tesseract=%d gs=%d uploaded=%v", tessCalls.Load(), gsCalls.Load(), uploaded.Load())
	}
}

func TestHocrLinks(t *testing.T) {
	for _, input := range []string{`{"@id":"https://example.test/hocr","format":"text/vnd.hocr+html"}`, `[{"id":"https://example.test/hocr","format":"text/vnd.hocr+html"}]`} {
		c := canvas{SeeAlso: []byte(input)}
		got, err := c.hocrURL()
		if err != nil || got != "https://example.test/hocr" {
			t.Fatalf("link = %q, error = %v", got, err)
		}
	}
}

func TestHocrFailureDoesNotRunTesseract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hocr" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("image"))
	}))
	defer server.Close()
	node, _ := url.Parse(server.URL + "/node/123")
	var c canvas
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"width":100,"height":100,"images":[{"resource":{"service":{"@id":%q}}}],"seeAlso":{"@id":%q,"format":"text/vnd.hocr+html"}}`, server.URL+"/image", server.URL+"/hocr")), &c); err != nil {
		t.Fatal(err)
	}
	called := false
	a := application{client: server.Client(), node: node, temp: t.TempDir(), maxWidth: 2000, command: func(context.Context, io.Reader, string, ...string) error { called = true; return nil }}
	if err := a.page(context.Background(), c, 0); err == nil || called {
		t.Fatalf("error = %v, ran OCR = %v", err, called)
	}
}

func TestCredentialsStayOnDrupalOrigin(t *testing.T) {
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credentials sent to external origin")
		}
	}))
	defer external.Close()
	node, _ := url.Parse("https://drupal.example/node/123")
	a := application{client: external.Client(), node: node, auth: "secret"}
	if _, err := a.request(context.Background(), http.MethodGet, external.URL, nil, nil); err != nil {
		t.Fatal(err)
	}
}
