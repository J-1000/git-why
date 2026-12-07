BINARY := git-why
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "0.1.0-dev")
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "local")
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)

.PHONY: build install test lint clean

build:
	go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/git-why

install:
	go install -ldflags "$(LDFLAGS)" ./cmd/git-why

test:
	go test -v -race ./...

lint:
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "Run gofmt -w ." && exit 1)

clean:
	rm -rf bin dist coverage.out
