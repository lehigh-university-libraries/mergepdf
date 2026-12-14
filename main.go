package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type canvas struct {
	Width, Height int
	Images        []struct {
		Resource struct {
			Service struct {
				ID          string          `json:"@id"`
				AlternateID string          `json:"id"`
				Context     json.RawMessage `json:"@context"`
				Type        string          `json:"type"`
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
	maxWidth, pdfDPI   int
	command            func(context.Context, io.Reader, string, ...string) error
	lookPath           func(string) (string, error)
}

func sameOrigin(a, b *url.URL) bool { return a.Scheme == b.Scheme && a.Host == b.Host }

type httpError struct {
	status  int
	message string
}

func (e *httpError) Error() string { return e.message }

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
	if file, ok := body.(*os.File); ok {
		info, err := file.Stat()
		if err != nil {
			return nil, err
		}
		req.ContentLength = info.Size()
		req.Body = io.NopCloser(file)
		req.GetBody = func() (io.ReadCloser, error) { return os.Open(file.Name()) }
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, &httpError{resp.StatusCode, fmt.Sprintf("%s: HTTP %s: %s", address, resp.Status, strings.TrimSpace(string(body)))}
	}
	return io.ReadAll(resp.Body)
}

func (a *application) retry(ctx context.Context, method, address string, body io.ReadSeeker, headers map[string]string) ([]byte, error) {
	var data []byte
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if body != nil {
			if _, err = body.Seek(0, io.SeekStart); err != nil {
				return nil, err
			}
		}
		var reader io.Reader
		if body != nil {
			reader = body
		}
		attemptCtx := ctx
		cancel := func() {}
		if method == http.MethodGet {
			attemptCtx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		}
		data, err = a.request(attemptCtx, method, address, reader, headers)
		cancel()
		if err == nil {
			return data, nil
		}
		var status *httpError
		var netErr net.Error
		if errors.As(err, &status) {
			if status.status != 429 && (status.status < 500 || status.status >= 600) {
				return nil, err
			}
		} else if !(errors.As(err, &netErr) && netErr.Timeout()) && !errors.Is(err, syscall.ECONNRESET) && !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	return nil, err
}

func (a *application) page(ctx context.Context, c canvas, i int) error {
	if len(c.Images) == 0 || (c.Images[0].Resource.Service.ID == "" && c.Images[0].Resource.Service.AlternateID == "") || c.Width <= 0 || c.Height <= 0 {
		return fmt.Errorf("missing image or canvas dimensions")
	}
	service := c.Images[0].Resource.Service
	imageURL := service.ID
	if imageURL == "" {
		imageURL = service.AlternateID
	}
	size := "full"
	if c.Width > a.maxWidth || c.Height > a.maxWidth {
		size = fmt.Sprintf("!%d,%d", a.maxWidth, a.maxWidth)
	} else if strings.Contains(string(service.Context), "/image/3/") || strings.HasPrefix(service.Type, "ImageService3") || strings.Contains(imageURL, "/iiif/3/") {
		size = "max"
	}
	imageURL = strings.TrimRight(imageURL, "/") + "/full/" + size + "/0/default.jpg"
	data, err := a.retry(ctx, http.MethodGet, imageURL, nil, nil)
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
		return a.command(ctx, nil, "tesseract", base+".jpg", base, "hocr")
	}
	data, err = a.retry(ctx, http.MethodGet, hocr, nil, nil)
	if err != nil {
		return fmt.Errorf("download hOCR: %w", err)
	}
	prepared, err := prepareHOCR(data, imageData, c.Width, c.Height)
	if err != nil {
		return fmt.Errorf("prepare hOCR: %w", err)
	}
	return os.WriteFile(base+".hocr", prepared, 0600)
}

func (a *application) run(ctx context.Context, threads int) error {
	if nodePath.FindStringSubmatch(a.node.Path) == nil {
		return fmt.Errorf("invalid node URL")
	}
	nodeURL := strings.TrimRight(a.node.String(), "/")
	data, err := a.retry(ctx, http.MethodGet, nodeURL+"/book-manifest", nil, nil)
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
	for _, c := range pages {
		link, err := c.hocrURL()
		if err != nil {
			return err
		}
		if link == "" {
			lookup := a.lookPath
			if lookup == nil {
				lookup = exec.LookPath
			}
			if _, err := lookup("tesseract"); err != nil {
				return fmt.Errorf("tesseract required for pages without hOCR: %w", err)
			}
			break
		}
	}
	data, err = a.retry(ctx, http.MethodGet, nodeURL+"?_format=json", nil, nil)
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

	base := *a.node
	base.Path = nodePath.FindStringSubmatch(base.Path)[1]
	base.RawQuery, base.Fragment = "", ""
	term := strings.TrimRight(base.String(), "/") + "/term_from_term_name?vocab=islandora_media_use&name=Original+File&_format=json"
	data, err = a.retry(ctx, http.MethodGet, term, nil, nil)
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
			} else {
				log.Printf("finished page %d/%d", i+1, len(pages))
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
	output := filepath.Join(a.temp, "ocr.pdf")
	if err = createPDF(ctx, a.temp, output, node.Title[0].Value, len(pages), a.pdfDPI); err != nil {
		return err
	}

	file, err := os.Open(output)
	if err != nil {
		return err
	}
	defer file.Close()
	now := time.Now()
	location := fmt.Sprintf("%s://derivatives/%04d/%02d/pc/%s.pdf", a.scheme, now.Year(), now.Month(), path.Base(strings.TrimRight(a.node.Path, "/")))
	_, err = a.retry(ctx, http.MethodPut, nodeURL+"/media/document/"+strconv.Itoa(terms[0].TID[0].Value), file, map[string]string{"Content-Type": "application/pdf", "Content-Location": location})
	return err
}

func runCommand(ctx context.Context, input io.Reader, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = input
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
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

var nodePath = regexp.MustCompile(`^(.*)/node/(\d+)/?$`)

func run() error {
	if len(os.Args) > 1 && os.Args[1] == "--assemble" {
		if len(os.Args) != 5 {
			return fmt.Errorf("usage: mergepdf --assemble PAGE_DIR OUTPUT_PDF PAGE_COUNT")
		}
		count, err := strconv.Atoi(os.Args[4])
		if err != nil || count < 1 {
			return fmt.Errorf("page count must be a positive integer")
		}
		dpi, err := positiveEnv("PDF_DPI", 300)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		output := os.Args[3]
		staged, err := os.CreateTemp(filepath.Dir(output), ".mergepdf-*.pdf")
		if err != nil {
			return err
		}
		stagedPath := staged.Name()
		defer os.Remove(stagedPath)
		if err := staged.Close(); err != nil {
			return err
		}
		if err := createPDF(ctx, os.Args[2], stagedPath, "", count, dpi); err != nil {
			return err
		}
		return os.Rename(stagedPath, output)
	}
	if len(os.Args) != 2 {
		return fmt.Errorf("usage: mergepdf NODE_URL")
	}
	node, err := url.Parse(os.Args[1])
	if err != nil || (node.Scheme != "http" && node.Scheme != "https") || node.Host == "" || node.RawQuery != "" || node.Fragment != "" || nodePath.FindStringSubmatch(node.Path) == nil || node.User != nil {
		return fmt.Errorf("invalid node URL")
	}
	node.Path = strings.TrimRight(node.Path, "/")
	threads, err := positiveEnv("MAX_THREADS", 5)
	if err != nil {
		return err
	}
	width, err := positiveEnv("MAX_WIDTH", 2000)
	if err != nil {
		return err
	}
	dpi, err := positiveEnv("PDF_DPI", 300)
	if err != nil {
		return err
	}
	temp, err := os.MkdirTemp("", "mergepdf-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 2 * time.Minute
	client := &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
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
	a := application{client: client, node: node, auth: os.Getenv("SCYLLARIDAE_AUTH"), temp: temp, scheme: scheme, maxWidth: width, pdfDPI: dpi, command: runCommand}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return a.run(ctx, threads)
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--assemble-tar" {
		dpi, err := positiveEnv("PDF_DPI", 300)
		if err == nil {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			err = assembleArchive(ctx, os.Stdin, os.Stdout, dpi)
		}
		if err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "-h" || os.Args[1] == "--help") {
		fmt.Println("usage: mergepdf NODE_URL\n       mergepdf --assemble PAGE_DIR OUTPUT_PDF PAGE_COUNT\n       mergepdf --assemble-tar < pages.tar > output.pdf")
		return
	}
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
	fmt.Println("OK")
}
