package main

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/net/html"
)

// createPDF embeds each image and places an invisible, searchable text layer
// over each hOCR word. Coordinates use the requested output resolution.
func createPDF(dir, output, title string, count, dpi int) error {
	pdf := fpdf.New("P", "pt", "A4", "")
	pdf.SetTitle(title, true)
	pdf.SetAutoPageBreak(false, 0)
	pdf.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	for i := 0; i < count; i++ {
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
		var textErr error
		var walk func(*html.Node)
		walk = func(n *html.Node) {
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
						var collect func(*html.Node) string
						collect = func(c *html.Node) string {
							if c.Type == html.TextNode {
								return c.Data
							}
							var s string
							for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
								s += collect(ch)
							}
							return s
						}
						text := strings.TrimSpace(collect(n))
						width, height := box[2]-box[0], box[3]-box[1]
						if text != "" && width > 0 && height > 0 {
							for _, r := range text {
								if r > 0xffff {
									textErr = fmt.Errorf("PDF font does not support character %U", r)
									return
								}
							}
							pdf.SetFont("Go", "", height)
							// Fit hOCR's separator within the word box so it does not
							// overlap the next word when their boxes touch.
							if next := n.NextSibling; next != nil && next.Type == html.TextNode && len(next.Data) > 0 {
								for _, r := range next.Data {
									if unicode.IsSpace(r) {
										text += " "
									}
									break
								}
							}
							natural := pdf.GetStringWidth(text)
							if natural > 0 {
								pdf.TransformBegin()
								pdf.TransformScaleX(width/natural*100, box[0], box[3])
								pdf.Text(box[0], box[3], text)
								pdf.TransformEnd()
							}
						}
					}
					return
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(doc)
		if textErr != nil {
			return textErr
		}
	}
	return pdf.OutputFileAndClose(output)
}
