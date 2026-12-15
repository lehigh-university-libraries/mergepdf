# mergepdf

Build a searchable PDF from an Islandora IIIF manifest and upload it to the source node. The CLI creates the PDF and searchable text layer in Go. Pages without hOCR use Tesseract to generate it.

```sh
mergepdf https://example.org/node/123
```

The command requires `tesseract` in `PATH` for pages without existing hOCR. Configure it with `SCYLLARIDAE_AUTH` (Drupal authorization header), `MAX_WIDTH` (default 2000), `MAX_THREADS` (default 5), `PDF_DPI` (default 300, controlling physical page size), and `URI_SCHEME` (uploaded file scheme).

The PDF text layer supports Unicode characters in the Basic Multilingual Plane. Unsupported characters are dropped with a warning. PDF assembly processes one page at a time, keeping image memory bounded as book length grows.

To assemble already transcribed pages locally, provide a directory containing
`img_0.jpg`, `img_0.hocr`, `img_1.jpg`, `img_1.hocr`, and so on, in page order:

```sh
mergepdf --assemble /path/to/pages output.pdf 2
```

The count is required, all pages must have both files, and `PDF_DPI` determines
their physical dimensions. This mode does not contact Islandora or run OCR.

For stream-based integrations, `mergepdf --assemble-tar` reads a tar archive
from standard input and writes the PDF to standard output. The archive must
contain the same files in strict page order: `img_0.jpg`, `img_0.hocr`,
`img_1.jpg`, `img_1.hocr`, and so on. It accepts at most 1,000 pages and
2 GiB of input. It stages the pages on disk and creates the entire PDF before
writing the response.

## Container image

[Islandora isle-buildkit](https://github.com/Islandora-Devops/isle-buildkit/tree/dc1e1368ba46afe9d138c672b4f160c536effd98/images/mergepdf)
packages the Linux AMD64 and ARM64 release binaries and maintains the
Scyllaridae configuration. Use `islandora/mergepdf:reuse-hocr` for both workflows.
The default configuration handles Islandora node requests. For a dedicated
archive assembly service, set `SCYLLARIDAE_YML_PATH=/app/scyllaridae-assemble.yml`
and POST the archive with content type `application/x-tar`.
