package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"codeberg.org/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/net/html"
)

// createPDF embeds each image and places an invisible, searchable text layer
// over each hOCR word. Coordinates use the requested output resolution.
func createPDF(ctx context.Context, dir, output, title string, count, dpi int) error {
	writer, err := newPDFWriter(output)
	if err != nil {
		return err
	}
	defer writer.Close()
	for i := 0; i < count; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		pdf := fpdf.New("P", "pt", "A4", "")
		pdf.SetTitle(title, true)
		pdf.SetAutoPageBreak(false, 0)
		pdf.AddUTF8FontFromBytes("Go", "", goregular.TTF)
		base := filepath.Join(dir, fmt.Sprintf("img_%d", i))
		data, err := os.ReadFile(base + ".jpg")
		if err != nil {
			return err
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return err
		}
		scale := 72.0 / float64(dpi)
		w, h := float64(cfg.Width)*scale, float64(cfg.Height)*scale
		pdf.AddPageFormat("P", fpdf.SizeType{Wd: w, Ht: h})
		pdf.RegisterImageOptionsReader(base, fpdf.ImageOptions{ImageType: "JPG"}, bytes.NewReader(data))
		pdf.ImageOptions(base, 0, 0, w, h, false, fpdf.ImageOptions{ImageType: "JPG"}, 0, "")
		pdf.SetTextRenderingMode(3)
		hocr, err := os.ReadFile(base + ".hocr")
		if err != nil {
			return err
		}
		doc, err := html.Parse(bytes.NewReader(hocr))
		if err != nil {
			return err
		}
		placeWords(pdf, doc, scale, i+1)
		var page bytes.Buffer
		if err := pdf.Output(&page); err != nil {
			return err
		}
		if err := writer.addPage(page.Bytes()); err != nil {
			return err
		}
	}
	if err := writer.finish(); err != nil {
		return err
	}
	return writer.Close()
}

func containsClass(value, class string) bool {
	for _, v := range strings.Fields(value) {
		if v == class {
			return true
		}
	}
	return false
}

func wordText(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var text strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		text.WriteString(wordText(c))
	}
	return text.String()
}

func placeWord(pdf *fpdf.Fpdf, box [4]float64, text string) {
	width, height := box[2]-box[0], box[3]-box[1]
	if text == "" || width <= 0 || height <= 0 {
		return
	}
	pdf.SetFont("Go", "", height)
	natural := pdf.GetStringWidth(text)
	if natural > 0 {
		pdf.TransformBegin()
		pdf.TransformScaleX(width/natural*100, box[0], box[3])
		pdf.Text(box[0], box[3], text)
		pdf.TransformEnd()
	}
}

func placeWords(pdf *fpdf.Fpdf, n *html.Node, scale float64, page int) {
	if n.Type == html.ElementNode {
		var class, title string
		for _, a := range n.Attr {
			if a.Key == "class" {
				class = a.Val
			}
			if a.Key == "title" {
				title = a.Val
			}
		}
		if containsClass(class, "ocrx_word") || containsClass(class, "ocr_word") {
			m := bboxPattern.FindStringSubmatch(title)
			if len(m) == 5 {
				var box [4]float64
				for j := range box {
					box[j], _ = strconv.ParseFloat(m[j+1], 64)
					box[j] *= scale
				}
				text := strings.Map(func(r rune) rune {
					if r > 0xffff {
						log.Printf("page %d: dropping unsupported character %U", page, r)
						return -1
					}
					return r
				}, strings.TrimSpace(wordText(n)))
				if next := n.NextSibling; next != nil && next.Type == html.TextNode && len(next.Data) > 0 {
					for _, r := range next.Data {
						if unicode.IsSpace(r) {
							text += " "
						}
						break
					}
				}
				placeWord(pdf, box, text)
			}
			return
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		placeWords(pdf, c, scale, page)
	}
}
