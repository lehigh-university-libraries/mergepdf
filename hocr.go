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

// prepareHOCR scales coordinates for the downloaded image and normalizes
// attributes: ExactImage only recognizes double-quoted title attributes whose
// first value is bbox. Scribe can emit single quotes and the IIIF image can be
// smaller than the canvas on which the hOCR coordinates are based.
func prepareHOCR(input, imageData []byte, canvasWidth, canvasHeight int) ([]byte, error) {
	imageInfo, _, err := image.DecodeConfig(bytes.NewReader(imageData))
	if err != nil {
		return nil, fmt.Errorf("decode image dimensions: %w", err)
	}
	if canvasWidth <= 0 || canvasHeight <= 0 {
		return nil, fmt.Errorf("invalid canvas dimensions")
	}
	doc, err := html.Parse(bytes.NewReader(input))
	if err != nil {
		return nil, err
	}
	xscale, yscale := float64(imageInfo.Width)/float64(canvasWidth), float64(imageInfo.Height)/float64(canvasHeight)
	var body *html.Node
	var visit func(*html.Node) error
	visit = func(node *html.Node) error {
		if body != nil && node.Type == html.TextNode {
			for _, r := range node.Data {
				if r > 255 {
					return fmt.Errorf("ExactImage cannot preserve character %U in PDF text", r)
				}
			}
		}
		if node.Type == html.ElementNode && node.Data == "body" {
			body = node
		}
		for i, attr := range node.Attr {
			if attr.Key != "title" {
				continue
			}
			indices := bboxPattern.FindStringSubmatchIndex(attr.Val)
			if indices == nil {
				continue
			}
			values := [4]int{}
			for n := range values {
				value, parseErr := strconv.ParseInt(attr.Val[indices[2+2*n]:indices[3+2*n]], 10, 32)
				if parseErr != nil {
					return fmt.Errorf("invalid hOCR bounding box: %w", parseErr)
				}
				scale := xscale
				if n%2 == 1 {
					scale = yscale
				}
				values[n] = int(math.Round(float64(value) * scale))
			}
			box := fmt.Sprintf("bbox %d %d %d %d", values[0], values[1], values[2], values[3])
			rest := strings.Trim(strings.TrimSpace(attr.Val[:indices[0]]+attr.Val[indices[1]:]), "; ")
			if rest != "" {
				box += "; " + rest
			}
			node.Attr[i].Val = box
		}
		for child := node.FirstChild; child != nil; {
			next := child.NextSibling
			if child.Type == html.ElementNode && (child.Data == "script" || child.Data == "style") {
				node.RemoveChild(child)
			} else {
				if err := visit(child); err != nil {
					return err
				}
				for _, attr := range child.Attr {
					if attr.Key == "class" && containsClass(attr.Val, "ocr_line") {
						node.InsertBefore(&html.Node{Type: html.ElementNode, Data: "br", DataAtom: 0}, next)
						break
					}
				}
			}
			child = next
		}
		return nil
	}
	if err := visit(doc); err != nil {
		return nil, err
	}
	if body == nil {
		return nil, fmt.Errorf("hOCR has no body")
	}
	var out bytes.Buffer
	for child := body.FirstChild; child != nil; child = child.NextSibling {
		if err := html.Render(&out, child); err != nil && err != io.EOF {
			return nil, err
		}
	}
	return out.Bytes(), nil
}

func containsClass(value, class string) bool {
	for _, item := range strings.Fields(value) {
		if item == class {
			return true
		}
	}
	return false
}
