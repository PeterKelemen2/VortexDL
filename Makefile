VERSION := $(shell cat VERSION)
LDFLAGS := -s -w -X github.com/PeterKelemen2/VortexDL/internal/version.Version=$(VERSION)

# Build tags for every go command here:
#   libsqlite3                  link the system SQLite (sqlite-dev / libsqlite3-dev)
#                               instead of compiling the copy bundled with the
#                               driver, which takes about a minute
#   sqlite_omit_load_extension  the app never loads SQLite extensions
#   netgo osusergo              pure-Go DNS and user lookup, also with CGO on
#   nethttpomithttp2            leave out HTTP/2: the server speaks plain HTTP/1.1
#                               behind the reverse proxy, and GitHub downloads
#                               work over HTTP/1.1
# A plain `go test ./...` without them works too, but compiles the bundled
# SQLite on its first run.
TAGS := libsqlite3 sqlite_omit_load_extension netgo osusergo nethttpomithttp2
export CGO_ENABLED := 1

IMAGE ?= vortex-dl

.PHONY: build test test-short vet web clean docker ffmpeg-matrix

## build: compile bin/vortexdl (embeds whatever is in web/dist), linked against
## the system SQLite
build:
	go build -trimpath -tags "$(TAGS)" -ldflags "$(LDFLAGS)" -o bin/vortexdl ./cmd/vortexdl

## test: all tests with the race detector
test:
	go test -race -tags "$(TAGS)" ./...

## test-short: skip the slow busy-timeout test
test-short:
	go test -short -tags "$(TAGS)" ./...

vet:
	go vet -tags "$(TAGS)" ./...
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)

## web: build the frontend and copy it into web/dist for embedding
web:
	cd frontend && npm ci && npm run build
	find web/dist -mindepth 1 ! -name .gitkeep -delete
	cp -R frontend/dist/. web/dist/

## docker: build the image, tagged $(IMAGE):$(VERSION) and $(IMAGE):local
docker:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) -t $(IMAGE):local .

## ffmpeg-matrix: build the minimal ffmpeg and run only its feature test matrix
ffmpeg-matrix:
	docker build --progress=plain --target ffmpeg-test -t $(IMAGE)-ffmpeg-test .

clean:
	rm -rf bin
	find web/dist -mindepth 1 ! -name .gitkeep -delete
