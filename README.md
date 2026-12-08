# mergepdf

Build a searchable PDF from an Islandora IIIF manifest and upload it to the source node. The CLI creates the PDF and searchable text layer in Go. Pages without hOCR use Tesseract to generate it.

```sh
mergepdf https://example.org/node/123
```

The command requires `tesseract` in `PATH` for pages without existing hOCR. Configure it with `SCYLLARIDAE_AUTH` (Drupal authorization header), `MAX_WIDTH` (default 2000), `MAX_THREADS` (default 5), `PDF_DPI` (default 300, controlling physical page size), and `URI_SCHEME` (uploaded file scheme).

The PDF text layer supports Unicode characters in the Basic Multilingual Plane. Unsupported characters are dropped with a warning. PDF assembly processes one page at a time, keeping image memory bounded as book length grows.
