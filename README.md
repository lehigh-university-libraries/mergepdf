# mergepdf

Build a searchable PDF from an Islandora IIIF manifest and upload it to the source node. Pages with hOCR use ExactImage's `hocr2pdf`; pages without hOCR use Tesseract. Ghostscript combines the pages.

```sh
mergepdf https://example.org/node/123
```

The command requires `hocr2pdf`, `tesseract`, and `gs` in `PATH`. Configure it with `SCYLLARIDAE_AUTH` (Drupal authorization header), `MAX_WIDTH` (default 2000), `MAX_THREADS` (default 5), and `URI_SCHEME` (uploaded file scheme).

ExactImage's PDF text layer cannot represent arbitrary Unicode. The command rejects unsupported characters instead of silently corrupting their text; this means some transcriptions cannot yet be published using this renderer.
