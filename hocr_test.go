package main

import (
	"bytes"
	"image"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestPrepareHOCR(t *testing.T) {
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 200, 100)), nil); err != nil {
		t.Fatal(err)
	}
	input := `<html><head><title>Ignored</title></head><body><span class='ocr_line' title='bbox 20 20 300 60'><span class='ocrx_word' title='bbox 20 20 100 60; x_wconf 42'>Café</span></span><script>ignore</script></body></html>`
	output, err := prepareHOCR([]byte(input), img.Bytes(), 400, 200)
	if err != nil {
		t.Fatal(err)
	}
	got := string(output)
	for _, want := range []string{`title="bbox 10 10 50 30; x_wconf 42"`, "Café", "<br/>"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "Ignored") || strings.Contains(got, "ignore") {
		t.Errorf("unexpected non-content in %q", got)
	}
}

func TestUnsupportedUnicodeFails(t *testing.T) {
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 10, 10)), nil); err != nil {
		t.Fatal(err)
	}
	_, err := prepareHOCR([]byte(`<span title="bbox 0 0 5 5">κόσμος</span>`), img.Bytes(), 10, 10)
	if err == nil {
		t.Fatal("non-Latin text would be corrupted")
	}
}

func TestExactImageSearchableAndAligned(t *testing.T) {
	for _, name := range []string{"hocr2pdf", "gs", "pdftotext"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is not installed", name)
		}
	}
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 200, 100)), nil); err != nil {
		t.Fatal(err)
	}
	input := `<html><body><span class='ocr_line' title='bbox 20 20 200 60'><span class='ocrx_word' title='bbox 20 20 100 60'>Café</span> <span class='ocrx_word' title='bbox 110 20 200 60'>Scribe</span></span></body></html>`
	prepared, err := prepareHOCR([]byte(input), img.Bytes(), 400, 200)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	imagePath, pdfPath := filepath.Join(dir, "page.jpg"), filepath.Join(dir, "page.pdf")
	if err := os.WriteFile(imagePath, img.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("hocr2pdf", "-i", imagePath, "-o", pdfPath)
	cmd.Stdin = bytes.NewReader(prepared)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hocr2pdf: %v: %s", err, out)
	}
	merged := filepath.Join(dir, "merged.pdf")
	if out, err := exec.Command("gs", "-q", "-dBATCH", "-dNOPAUSE", "-sDEVICE=pdfwrite", "-sOutputFile="+merged, pdfPath).CombinedOutput(); err != nil {
		t.Fatalf("merge: %v: %s", err, out)
	}
	out, err := exec.Command("pdftotext", "-bbox", merged, "-").CombinedOutput()
	if err != nil {
		t.Fatalf("extract: %v: %s", err, out)
	}
	if !bytes.Contains(out, []byte("Café")) || !bytes.Contains(out, []byte("Scribe")) {
		t.Fatalf("missing text: %s", out)
	}
	match := regexp.MustCompile(`xMin="([0-9.]+)"[^>]*>Café`).FindSubmatch(out)
	if len(match) != 2 {
		t.Fatalf("missing word coordinates: %s", out)
	}
	x, err := strconv.ParseFloat(string(match[1]), 64)
	if err != nil || math.Abs(x-2.4) > 1 {
		t.Fatalf("word x = %v, want 2.4 points: %s", x, out)
	}
}
