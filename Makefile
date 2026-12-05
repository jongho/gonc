.PHONY: all build test test-static test-race vet clean realclean

GOFLAGS ?= -trimpath
LDFLAGS ?= -s -w

all: build

build:
	mkdir -p bin
	CGO_ENABLED=0 go build $(GOFLAGS) -ldflags="$(LDFLAGS)" -o bin/gonc ./cmd/gonc

test:
	go test ./...

test-static:
	CGO_ENABLED=0 go test ./...

test-race:
	go test -race ./...

vet:
	go vet ./...

realclean clean:
	rm -f bin/gonc
