package main

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// pdfWriter joins the independently generated pages while writing each object
// immediately. Only one page PDF and the small cross-reference table reside in memory.
type pdfWriter struct {
	file    *os.File
	offsets []int64
	pages   []int
	info    int
}

var pdfRef = regexp.MustCompile(`\b(\d+) 0 R\b`)
var pdfInfo = regexp.MustCompile(`/Info (\d+) 0 R`)

func newPDFWriter(name string) (*pdfWriter, error) {
	f, err := os.Create(name)
	if err != nil {
		return nil, err
	}
	w := &pdfWriter{file: f, offsets: []int64{0, 0}}
	_, err = f.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	if err != nil {
		f.Close()
		return nil, err
	}
	return w, nil
}
func (w *pdfWriter) Close() error { return w.file.Close() }
func (w *pdfWriter) object(id int, data []byte) error {
	pos, err := w.file.Seek(0, 1)
	if err != nil {
		return err
	}
	w.offsets[id] = pos
	if _, err = fmt.Fprintf(w.file, "%d 0 obj\n", id); err != nil {
		return err
	}
	if _, err = w.file.Write(data); err != nil {
		return err
	}
	_, err = w.file.WriteString("\nendobj\n")
	return err
}
func (w *pdfWriter) addPage(data []byte) error {
	// fpdf emits a traditional xref table with uncompressed object dictionaries.
	at := bytes.LastIndex(data, []byte("\nstartxref\n"))
	if at < 0 {
		return fmt.Errorf("missing PDF cross-reference")
	}
	var xref int
	if _, err := fmt.Sscanf(string(data[at:]), "\nstartxref\n%d", &xref); err != nil || xref < 0 || xref >= len(data) {
		return fmt.Errorf("invalid PDF cross-reference")
	}
	lines := strings.Split(string(data[xref:]), "\n")
	var first, count int
	if len(lines) < 3 || lines[0] != "xref" {
		return fmt.Errorf("invalid PDF xref table")
	}
	if _, err := fmt.Sscanf(lines[1], "%d %d", &first, &count); err != nil || first != 0 || count < 3 || len(lines) < count+2 {
		return fmt.Errorf("invalid PDF object count")
	}
	offsets := make([]int, count)
	for i := 1; i < count; i++ {
		if _, err := fmt.Sscanf(lines[i+2], "%d", &offsets[i]); err != nil || offsets[i] < 0 || offsets[i] >= xref {
			return fmt.Errorf("invalid PDF object offset")
		}
	}
	// Object 1 is the page tree; all page trees share the new root.
	base := len(w.offsets) - 2
	for i := 2; i < count; i++ {
		w.offsets = append(w.offsets, 0)
	}
	mapped := func(n int) int {
		if n == 1 {
			return 1
		}
		return base + n
	}
	if w.info == 0 {
		if match := pdfInfo.FindSubmatch(data[xref:]); len(match) == 2 {
			n, _ := strconv.Atoi(string(match[1]))
			w.info = mapped(n)
		}
	}
	found := false
	for i := 2; i < count; i++ {
		start := offsets[i]
		end := xref
		for j := 1; j < count; j++ {
			if offsets[j] > start && offsets[j] < end {
				end = offsets[j]
			}
		}
		obj := data[start:end]
		header := bytes.IndexByte(obj, '\n')
		tail := bytes.LastIndex(obj, []byte("endobj"))
		if header < 0 || tail < header {
			return fmt.Errorf("invalid PDF object")
		}
		body := obj[header+1 : tail]
		if bytes.Contains(body, []byte("/Type /Page\n")) {
			w.pages = append(w.pages, mapped(i))
			found = true
		}
		stream := bytes.Index(body, []byte("\nstream\n"))
		if stream < 0 {
			stream = len(body)
		}
		prefix := pdfRef.ReplaceAllFunc(body[:stream], func(ref []byte) []byte {
			m := pdfRef.FindSubmatch(ref)
			n, _ := strconv.Atoi(string(m[1]))
			return []byte(fmt.Sprintf("%d 0 R", mapped(n)))
		})
		rewritten := append(prefix, body[stream:]...)
		if err := w.object(mapped(i), rewritten); err != nil {
			return err
		}
	}
	if !found {
		return fmt.Errorf("missing PDF page")
	}
	return nil
}
func (w *pdfWriter) finish() error {
	var kids strings.Builder
	for _, id := range w.pages {
		fmt.Fprintf(&kids, "%d 0 R ", id)
	}
	if err := w.object(1, []byte(fmt.Sprintf("<</Type /Pages /Kids [%s] /Count %d>>", kids.String(), len(w.pages)))); err != nil {
		return err
	}
	catalog := len(w.offsets)
	w.offsets = append(w.offsets, 0)
	if err := w.object(catalog, []byte("<</Type /Catalog /Pages 1 0 R>>")); err != nil {
		return err
	}
	pos, err := w.file.Seek(0, 1)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(w.file, "xref\n0 %d\n0000000000 65535 f \n", len(w.offsets)); err != nil {
		return err
	}
	for _, off := range w.offsets[1:] {
		if _, err = fmt.Fprintf(w.file, "%010d 00000 n \n", off); err != nil {
			return err
		}
	}
	info := ""
	if w.info != 0 {
		info = fmt.Sprintf(" /Info %d 0 R", w.info)
	}
	_, err = fmt.Fprintf(w.file, "trailer\n<</Size %d /Root %d 0 R%s>>\nstartxref\n%d\n%%%%EOF\n", len(w.offsets), catalog, info, pos)
	return err
}
