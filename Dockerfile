# syntax=docker/dockerfile:1.29@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
FROM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -o /out/mergepdf .

FROM islandora/scyllaridae:7@sha256:60cdaf50484ec1f6ec1d62626d682acb6bdd38d309591bc33a47e5075b66ad53
# renovate: datasource=repology depName=alpine_3_24/tesseract-ocr
ARG TESSERACT_VERSION=5.5.2-r0
RUN apk add --no-cache tesseract-ocr="${TESSERACT_VERSION}" tesseract-ocr-data-eng="${TESSERACT_VERSION}"
COPY --from=build /out/mergepdf /app/mergepdf
COPY scyllaridae.yml /app/scyllaridae.yml
COPY scyllaridae-assemble.yml /app/scyllaridae-assemble.yml
