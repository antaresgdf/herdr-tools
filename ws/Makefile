.PHONY: all lint test build

# Releases come from make dist in the repository root (tools/dist.mjs);
# The mods install them (shared/bootstrap.js). build is for trying the CLIs here.

all: lint test

lint:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	go vet ./...

test:
	go test -race -count=1 ./...

build:
	go build -o bin/ws ./cmd/ws
	go build -o bin/herdr-agents ./cmd/herdr-agents
	go build -o bin/herdr-bots ./cmd/herdr-bots
	go build -o bin/herdr-tools ./cmd/herdr-tools
