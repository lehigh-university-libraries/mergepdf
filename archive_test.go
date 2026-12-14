package main

import (
	"archive/tar"
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAssembleArchive(t *testing.T) {
	var imageData bytes.Buffer
	if err := jpeg.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 100, 100)), nil); err != nil {
		t.Fatal(err)
	}
	var input bytes.Buffer
	tw := tar.NewWriter(&input)
	entries := []struct {
		name string
		data []byte
	}{
		{"img_0.jpg", imageData.Bytes()},
		{"img_0.hocr", []byte(`<span class="ocrx_word" title="bbox 0 0 80 50">First</span>`)},
		{"img_1.jpg", imageData.Bytes()},
		{"img_1.hocr", []byte(`<span class="ocrx_word" title="bbox 0 0 80 50">Second</span>`)},
	}
	for _, entry := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: entry.name, Mode: 0600, Size: int64(len(entry.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := assembleArchive(context.Background(), bytes.NewReader(input.Bytes()), &output, 300); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(output.Bytes(), []byte("%PDF-")) {
		t.Fatal("missing PDF output")
	}
	if _, err := exec.LookPath("pdftotext"); err == nil {
		path := filepath.Join(t.TempDir(), "pages.pdf")
		if err := os.WriteFile(path, output.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		text, err := exec.Command("pdftotext", path, "-").CombinedOutput()
		first, second := strings.Index(string(text), "First"), strings.Index(string(text), "Second")
		if err != nil || first < 0 || second <= first {
			t.Fatalf("incorrect page text or order: %q, %v", text, err)
		}
	}
	var hostile bytes.Buffer
	tw = tar.NewWriter(&hostile)
	if err := tw.WriteHeader(&tar.Header{Name: "../escape.jpg", Size: 1, Mode: 0600}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if err := assembleArchive(context.Background(), &hostile, &output, 300); err == nil || output.Len() != 0 {
		t.Fatal("unsafe archive was accepted")
	}
}
