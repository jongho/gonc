.PHONY: all build test test-race vet clean realclean

all: build

build:
	mkdir -p bin
	go build -o bin/gonc ./cmd/gonc

test:
	go test ./...

test-race:
	go test -race ./...

vet:
	go vet ./...

realclean clean:
	rm -f bin/gonc
