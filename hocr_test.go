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
	"testing"
)

func TestSearchableUnicodeAndAlignment(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is not installed")
	}
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 200, 100)), nil); err != nil {
		t.Fatal(err)
	}
	input := `<span class='ocr_line'><span class='ocrx_word' title='bbox 20 20 100 60'>Café</span> <span class='ocrx_word' title='bbox 110 20 200 60'>漢字</span></span>`
	hocr, err := prepareHOCR([]byte(input), img.Bytes(), 400, 200)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	base := filepath.Join(dir, "img_0")
	if err = os.WriteFile(base+".jpg", img.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(base+".hocr", hocr, 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "out.pdf")
	if err = createPDF(dir, output, "test", 1, 70); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("pdfinfo"); err == nil {
		info, err := exec.Command("pdfinfo", output).CombinedOutput()
		if err != nil || !bytes.Contains(info, []byte("205.71 x 102.86 pts")) {
			t.Fatalf("unexpected page size: %v: %s", err, info)
		}
	}
	out, err := exec.Command("pdftotext", "-bbox", output, "-").CombinedOutput()
	if err != nil {
		t.Fatalf("extract: %v: %s", err, out)
	}
	for _, want := range []string{"Café", "漢字"} {
		if !bytes.Contains(out, []byte(want)) {
			t.Fatalf("missing %s: %s", want, out)
		}
	}
	match := regexp.MustCompile(`xMin="([0-9.]+)"[^>]*>Café`).FindSubmatch(out)
	if len(match) != 2 {
		t.Fatalf("missing coordinates: %s", out)
	}
	x, err := strconv.ParseFloat(string(match[1]), 64)
	if err != nil || math.Abs(x-72.0/7.0) > 0.1 {
		t.Fatalf("word x = %v: %s", x, out)
	}
}

func TestUnsupportedSupplementaryUnicode(t *testing.T) {
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 20, 20)), nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	base := filepath.Join(dir, "img_0")
	if err := os.WriteFile(base+".jpg", img.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base+".hocr", []byte(`<span class="ocrx_word" title="bbox 0 0 10 10">𐀀</span>`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := createPDF(dir, filepath.Join(dir, "out.pdf"), "test", 1, 70); err == nil {
		t.Fatal("expected unsupported character error")
	}
}
