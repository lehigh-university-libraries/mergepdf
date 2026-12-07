package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type canvas struct {
	Width, Height int
	Images        []struct {
		Resource struct {
			Service struct {
				ID string `json:"@id"`
			} `json:"service"`
		} `json:"resource"`
	} `json:"images"`
	SeeAlso json.RawMessage `json:"seeAlso"`
}

type resource struct {
	ID          string `json:"@id"`
	AlternateID string `json:"id"`
	Format      string `json:"format"`
}

func (c canvas) hocrURL() (string, error) {
	if len(c.SeeAlso) == 0 || string(c.SeeAlso) == "null" {
		return "", nil
	}
	var entries []resource
	if c.SeeAlso[0] == '[' {
		if err := json.Unmarshal(c.SeeAlso, &entries); err != nil {
			return "", err
		}
	} else {
		var entry resource
		if err := json.Unmarshal(c.SeeAlso, &entry); err != nil {
			return "", err
		}
		entries = []resource{entry}
	}
	for _, e := range entries {
		if e.Format == "text/vnd.hocr+html" {
			if e.ID != "" {
				return e.ID, nil
			}
			return e.AlternateID, nil
		}
	}
	return "", nil
}

type application struct {
	client             *http.Client
	node               *url.URL
	auth, temp, scheme string
	maxWidth           int
	command            func(context.Context, io.Reader, string, ...string) error
}

func sameOrigin(a, b *url.URL) bool { return a.Scheme == b.Scheme && a.Host == b.Host }

func (a *application) request(ctx context.Context, method, address string, body io.Reader, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, err
	}
	if a.auth != "" && sameOrigin(a.node, req.URL) {
		req.Header.Set("Authorization", a.auth)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s: HTTP %s", address, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

func (a *application) page(ctx context.Context, c canvas, i int) error {
	if len(c.Images) == 0 || c.Images[0].Resource.Service.ID == "" || c.Width <= 0 || c.Height <= 0 {
		return fmt.Errorf("missing image or canvas dimensions")
	}
	imageURL := c.Images[0].Resource.Service.ID
	size := "full"
	if c.Width > a.maxWidth {
		size = strconv.Itoa(a.maxWidth) + ","
	} else if strings.Contains(imageURL, "/iiif/3/") {
		size = "max"
	}
	imageURL += "/full/" + size + "/0/default.jpg"
	var data []byte
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		data, err = a.request(ctx, http.MethodGet, imageURL, nil, nil)
		if err == nil {
			break
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	if err != nil {
		return err
	}
	base := filepath.Join(a.temp, fmt.Sprintf("img_%d", i))
	if err = os.WriteFile(base+".jpg", data, 0600); err != nil {
		return err
	}
	imageData := data
	hocr, err := c.hocrURL()
	if err != nil {
		return err
	}
	if hocr == "" {
		return a.command(ctx, nil, "tesseract", base+".jpg", base, "pdf")
	}
	data, err = a.request(ctx, http.MethodGet, hocr, nil, nil)
	if err != nil {
		return fmt.Errorf("download hOCR: %w", err)
	}
	prepared, err := prepareHOCR(data, imageData, c.Width, c.Height)
	if err != nil {
		return fmt.Errorf("prepare hOCR: %w", err)
	}
	return a.command(ctx, bytes.NewReader(prepared), "hocr2pdf", "-i", base+".jpg", "-o", base+".pdf")
}

func (a *application) run(ctx context.Context, threads int) error {
	nodeURL := strings.TrimRight(a.node.String(), "/")
	data, err := a.request(ctx, http.MethodGet, nodeURL+"/book-manifest", nil, nil)
	if err != nil {
		return err
	}
	var manifest struct {
		Sequences []struct {
			Canvases []canvas `json:"canvases"`
		} `json:"sequences"`
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	if len(manifest.Sequences) == 0 || len(manifest.Sequences[0].Canvases) == 0 {
		return fmt.Errorf("manifest contains no canvases")
	}
	pages := manifest.Sequences[0].Canvases
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, threads)
	var wg sync.WaitGroup
	var once sync.Once
	var pageErr error
	for i, c := range pages {
		wg.Add(1)
		go func(i int, c canvas) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			if err := a.page(ctx, c, i); err != nil {
				once.Do(func() { pageErr = fmt.Errorf("page %d: %w", i+1, err); cancel() })
			}
		}(i, c)
	}
	wg.Wait()
	if pageErr != nil {
		return pageErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err = a.request(ctx, http.MethodGet, nodeURL+"?_format=json", nil, nil)
	if err != nil {
		return err
	}
	var node struct {
		Title []struct {
			Value string `json:"value"`
		} `json:"title"`
	}
	if err = json.Unmarshal(data, &node); err != nil {
		return err
	}
	if len(node.Title) == 0 {
		return fmt.Errorf("node has no title")
	}
	title := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`, "\n", " ", "\r", " ").Replace(node.Title[0].Value)
	metadata := filepath.Join(a.temp, "metadata.txt")
	if err = os.WriteFile(metadata, []byte("[ /Title ("+title+")/DOCINFO pdfmark\n"), 0600); err != nil {
		return err
	}
	output := filepath.Join(a.temp, "ocr.pdf")
	args := []string{"-dBATCH", "-dNOPAUSE", "-dQUIET", "-sDEVICE=pdfwrite", "-dPDFA", "-dNOOUTERSAVE", "-dAutoRotatePages=/None", "-sOutputFile=" + output}
	for i := range pages {
		args = append(args, filepath.Join(a.temp, fmt.Sprintf("img_%d.pdf", i)))
	}
	args = append(args, metadata)
	if err = a.command(ctx, nil, "gs", args...); err != nil {
		return err
	}
	base := *a.node
	base.Path = path.Dir(path.Dir(base.Path))
	base.RawQuery, base.Fragment = "", ""
	term := strings.TrimRight(base.String(), "/") + "/term_from_term_name?vocab=islandora_media_use&name=Original+File&_format=json"
	data, err = a.request(ctx, http.MethodGet, term, nil, nil)
	if err != nil {
		return err
	}
	var terms []struct {
		TID []struct {
			Value int `json:"value"`
		} `json:"tid"`
	}
	if err = json.Unmarshal(data, &terms); err != nil {
		return err
	}
	if len(terms) == 0 || len(terms[0].TID) == 0 {
		return fmt.Errorf("Original File media use not found")
	}
	file, err := os.Open(output)
	if err != nil {
		return err
	}
	defer file.Close()
	now := time.Now()
	location := fmt.Sprintf("%s://derivatives/%04d/%02d/pc/%s.pdf", a.scheme, now.Year(), now.Month(), path.Base(a.node.Path))
	_, err = a.request(ctx, http.MethodPut, nodeURL+"/media/document/"+strconv.Itoa(terms[0].TID[0].Value), file, map[string]string{"Content-Type": "application/pdf", "Content-Location": location})
	return err
}

func runCommand(ctx context.Context, input io.Reader, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = input
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, out)
	}
	return nil
}

func positiveEnv(name string, fallback int) (int, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return n, nil
}

func run() error {
	if len(os.Args) != 2 {
		return fmt.Errorf("usage: mergepdf NODE_URL")
	}
	node, err := url.Parse(os.Args[1])
	if err != nil || (node.Scheme != "http" && node.Scheme != "https") || node.Host == "" || node.RawQuery != "" || node.Fragment != "" {
		return fmt.Errorf("invalid node URL")
	}
	threads, err := positiveEnv("MAX_THREADS", 5)
	if err != nil {
		return err
	}
	width, err := positiveEnv("MAX_WIDTH", 2000)
	if err != nil {
		return err
	}
	temp, err := os.MkdirTemp("", "mergepdf-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	client := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		if !sameOrigin(req.URL, via[0].URL) {
			req.Header.Del("Authorization")
		}
		return nil
	}}
	scheme := os.Getenv("URI_SCHEME")
	if scheme == "" {
		scheme = "private"
	}
	a := application{client: client, node: node, auth: os.Getenv("SCYLLARIDAE_AUTH"), temp: temp, scheme: scheme, maxWidth: width, command: runCommand}
	return a.run(context.Background(), threads)
}

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
	fmt.Println("OK")
}
