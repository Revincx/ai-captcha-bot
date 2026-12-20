BINARY := bin/ai-captcha-bot
CMD := ./cmd/bot
CONFIG ?= config.yaml

.PHONY: all build test test-race vet run clean

all: vet test build

build:
	CGO_ENABLED=0 go build -o $(BINARY) $(CMD)

vet:
	go vet ./...

test:
	go test -v ./...

test-race:
	go test -v -race ./...

run: build
	./$(BINARY) -config $(CONFIG)

clean:
	rm -rf bin/ coverage.out
