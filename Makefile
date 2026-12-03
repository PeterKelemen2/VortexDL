VERSION := $(shell cat VERSION)
LDFLAGS := -s -w -X github.com/PeterKelemen2/VortexDL/internal/version.Version=$(VERSION)

.PHONY: build test test-short vet web clean

## build: compile bin/vortexdl (embeds whatever is in web/dist)
build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/vortexdl ./cmd/vortexdl

## test: all tests with the race detector
test:
	go test -race ./...

## test-short: skip the slow busy-timeout test
test-short:
	go test -short ./...

vet:
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)

## web: build the frontend and copy it into web/dist for embedding
web:
	cd frontend && npm ci && npm run build
	find web/dist -mindepth 1 ! -name .gitkeep -delete
	cp -R frontend/dist/. web/dist/

clean:
	rm -rf bin
	find web/dist -mindepth 1 ! -name .gitkeep -delete
