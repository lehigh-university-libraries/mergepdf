package main

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// assembleArchive accepts ordered, paired page files and streams the result.
// Fixed names and regular-file checks prevent archive paths from escaping the
// private workspace. Individual entries and the complete input are bounded.
func assembleArchive(ctx context.Context, input io.Reader, output io.Writer, dpi int) error {
	dir, err := os.MkdirTemp("", "mergepdf-pages-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	limited := &io.LimitedReader{R: input, N: 2<<30 + 1}
	archive := tar.NewReader(limited)
	count := 0
	for count < 1000 {
		for i, ext := range []string{"jpg", "hocr"} {
			header, err := archive.Next()
			if err == io.EOF && i == 0 && count > 0 {
				return finishArchive(ctx, limited, dir, count, dpi, output)
			}
			name := fmt.Sprintf("img_%d.%s", count, ext)
			maximum := int64(100 << 20)
			if ext == "hocr" {
				maximum = 32 << 20
			}
			if err != nil || header.Typeflag != tar.TypeReg || header.Name != name || header.Size <= 0 || header.Size > maximum || limited.N <= header.Size {
				return fmt.Errorf("invalid page archive")
			}
			file, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(file, archive)
			closeErr := file.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
		count++
	}
	if _, err := archive.Next(); err != io.EOF {
		return fmt.Errorf("page archive exceeds page limit")
	}
	return finishArchive(ctx, limited, dir, count, dpi, output)
}

func finishArchive(ctx context.Context, input *io.LimitedReader, dir string, count, dpi int, output io.Writer) error {
	if _, err := io.Copy(io.Discard, input); err != nil || input.N <= 0 {
		return fmt.Errorf("page archive exceeds input limit")
	}
	path := filepath.Join(dir, "output.pdf")
	if err := createPDF(ctx, dir, path, "", count, dpi); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = io.Copy(output, file)
	return err
}
