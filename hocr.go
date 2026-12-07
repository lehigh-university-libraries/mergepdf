package main

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

var bboxPattern = regexp.MustCompile(`\bbbox\s+(\d+)\s+(\d+)\s+(\d+)\s+(\d+)`)

// prepareHOCR maps canvas coordinates to the dimensions of the downloaded image.
func prepareHOCR(input, imageData []byte, canvasWidth, canvasHeight int) ([]byte, error) {
	img, _, err := image.DecodeConfig(bytes.NewReader(imageData))
	if err != nil {
		return nil, err
	}
	if canvasWidth <= 0 || canvasHeight <= 0 {
		return nil, fmt.Errorf("invalid canvas dimensions")
	}
	doc, err := html.Parse(bytes.NewReader(input))
	if err != nil {
		return nil, err
	}
	var visit func(*html.Node) error
	visit = func(n *html.Node) error {
		for i, a := range n.Attr {
			if a.Key != "title" {
				continue
			}
			m := bboxPattern.FindStringSubmatchIndex(a.Val)
			if m == nil {
				continue
			}
			var b [4]int
			for j := range b {
				v, e := strconv.ParseInt(a.Val[m[2+j*2]:m[3+j*2]], 10, 32)
				if e != nil {
					return e
				}
				scale := float64(img.Width) / float64(canvasWidth)
				if j%2 == 1 {
					scale = float64(img.Height) / float64(canvasHeight)
				}
				b[j] = int(math.Round(float64(v) * scale))
			}
			n.Attr[i].Val = fmt.Sprintf("bbox %d %d %d %d", b[0], b[1], b[2], b[3])
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if err := visit(c); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(doc); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := html.Render(&out, doc); err != nil && err != io.EOF {
		return nil, err
	}
	return out.Bytes(), nil
}
func containsClass(value, class string) bool {
	for _, v := range strings.Fields(value) {
		if v == class {
			return true
		}
	}
	return false
}
