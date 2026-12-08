package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMixedManifest(t *testing.T) {
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 200, 100)), nil); err != nil {
		t.Fatal(err)
	}
	second := image.NewRGBA(image.Rect(0, 0, 200, 100))
	second.Set(0, 0, color.White)
	var img2 bytes.Buffer
	if err := jpeg.Encode(&img2, second, nil); err != nil {
		t.Fatal(err)
	}
	secondDone := make(chan struct{})
	var uploaded atomic.Bool
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "test-token" {
			t.Errorf("missing authorization for %s", r.URL.Path)
		}
		switch {
		case r.URL.Path == "/node/123/book-manifest":
			fmt.Fprintf(w, `{"sequences":[{"canvases":[{"width":400,"height":200,"images":[{"resource":{"service":{"@id":%q}}}],"seeAlso":{"@id":%q,"format":"text/vnd.hocr+html"}},{"width":400,"height":200,"images":[{"resource":{"service":{"@id":%q}}}]}]}]}`, server.URL+"/image/1", server.URL+"/page.hocr", server.URL+"/image/2")
		case strings.HasPrefix(r.URL.Path, "/image/1/"):
			select {
			case <-secondDone:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write(img.Bytes())
		case strings.HasPrefix(r.URL.Path, "/image/2/"):
			_, _ = w.Write(img2.Bytes())
		case r.URL.Path == "/page.hocr":
			_, _ = io.WriteString(w, `<span class="ocrx_word" title="bbox 10 10 100 50">Scribe</span>`)
		case r.URL.Path == "/node/123":
			_, _ = io.WriteString(w, `{"title":[{"value":"Test (book)"}]}`)
		case r.URL.Path == "/term_from_term_name":
			_, _ = io.WriteString(w, `[{"tid":[{"value":42}]}]`)
		case r.URL.Path == "/node/123/media/document/42" && r.Method == http.MethodPut:
			if r.ContentLength <= 0 {
				t.Error("upload missing Content-Length")
			}
			if r.Header.Get("Content-Type") != "application/pdf" || !strings.Contains(r.Header.Get("Content-Location"), "/pc/123.pdf") {
				t.Error("incorrect upload headers")
			}
			body, _ := io.ReadAll(r.Body)
			if !bytes.HasPrefix(body, []byte("%PDF")) {
				t.Errorf("upload = %q", body)
			}
			first, second := bytes.Index(body, img.Bytes()), bytes.Index(body, img2.Bytes())
			if first < 0 || second < 0 || first >= second {
				t.Errorf("images are not in manifest order: %d, %d", first, second)
			}
			if _, err := exec.LookPath("pdftotext"); err == nil {
				file := filepath.Join(t.TempDir(), "uploaded.pdf")
				if err := os.WriteFile(file, body, 0600); err != nil {
					t.Error(err)
				} else {
					text, err := exec.Command("pdftotext", "-layout", file, "-").CombinedOutput()
					first, second := bytes.Index(text, []byte("Scribe")), bytes.Index(text, []byte("fallback"))
					if err != nil || first < 0 || second < 0 || first >= second {
						t.Errorf("text is not in manifest order: %q, %v", text, err)
					}
				}
			}
			uploaded.Store(true)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	node, _ := url.Parse(server.URL + "/node/123/")
	var tessCalls atomic.Int32
	a := application{client: server.Client(), node: node, auth: "test-token", temp: t.TempDir(), scheme: "private", maxWidth: 2000, pdfDPI: 150}
	a.lookPath = func(string) (string, error) { return "tesseract", nil }
	a.command = func(_ context.Context, _ io.Reader, name string, args ...string) error {
		if name != "tesseract" || !strings.HasSuffix(args[1], "img_1") || args[2] != "hocr" {
			return fmt.Errorf("unexpected command: %s %v", name, args)
		}
		tessCalls.Add(1)
		defer close(secondDone)
		return os.WriteFile(args[1]+".hocr", []byte(`<span class="ocrx_word" title="bbox 10 10 50 25">fallback</span>`), 0600)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.run(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if tessCalls.Load() != 1 || !uploaded.Load() {
		t.Fatalf("tesseract=%d uploaded=%v", tessCalls.Load(), uploaded.Load())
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

func TestRetryStatusAndUpload(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if r.URL.Path == "/missing" {
			http.Error(w, "not found details", http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if r.ContentLength != 7 || string(body) != "content" {
			t.Errorf("attempt %d: length %d body %q", n, r.ContentLength, body)
		}
		if n == 1 {
			http.Error(w, "try again", http.StatusServiceUnavailable)
			return
		}
	}))
	defer server.Close()
	node, _ := url.Parse(server.URL + "/node/1")
	a := application{client: server.Client(), node: node}
	_, err := a.retry(context.Background(), http.MethodGet, server.URL+"/missing", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "not found details") || attempts.Load() != 1 {
		t.Fatalf("error %v, attempts %d", err, attempts.Load())
	}
	attempts.Store(0)
	file, err := os.CreateTemp(t.TempDir(), "upload")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString("content"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.retry(context.Background(), http.MethodPut, server.URL+"/upload", file, nil); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts %d", attempts.Load())
	}
}

func TestNodePath(t *testing.T) {
	for _, tc := range []struct {
		path, root, id string
		valid          bool
	}{
		{"/node/123", "", "123", true}, {"/prefix/node/123/", "/prefix", "123", true},
		{"/books/my-book", "", "", false}, {"/node/no", "", "", false},
	} {
		m := nodePath.FindStringSubmatch(tc.path)
		if (m != nil) != tc.valid || (tc.valid && (m[1] != tc.root || m[2] != tc.id)) {
			t.Errorf("%q: %v", tc.path, m)
		}
	}
}

func TestPreserveHOCRMetadata(t *testing.T) {
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 10, 10)), nil); err != nil {
		t.Fatal(err)
	}
	data, err := prepareHOCR([]byte(`<span title="baseline 0 1; bbox 0 0 20 20; x_wconf 95">word</span>`), img.Bytes(), 20, 20)
	if err != nil || !strings.Contains(string(data), "baseline 0 1; bbox 0 0 10 10; x_wconf 95") {
		t.Fatalf("%s: %v", data, err)
	}
}
