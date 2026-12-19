# syntax=docker/dockerfile:1
FROM golang:1.25-alpine AS build
WORKDIR /src

# download dependencies first for better layer caching
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/MangalibDownloader .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 app \
    # named volumes are mounted owned by root; pre-create and chown the
    # data directory so the non-root app user can write into the volume
    && mkdir -p /app/data \
    && chown app:app /app/data

WORKDIR /app
COPY --from=build /out/MangalibDownloader /usr/local/bin/mangalib-downloader

# data volume for downloads, job state and logs
VOLUME /app/data
USER app

ENV MD_DATA_DIR=/app/data \
    MD_ADDR=:8080

EXPOSE 8080

ENTRYPOINT ["mangalib-downloader"]
# default: run the web server; pass a URL as first arg to use CLI mode
CMD ["serve"]