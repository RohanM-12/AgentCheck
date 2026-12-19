BINARY := tracecheck
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X github.com/RohanM-12/AgentCheck/internal/buildinfo.Version=$(VERSION) \
	-X github.com/RohanM-12/AgentCheck/internal/buildinfo.Commit=$(COMMIT) \
	-X github.com/RohanM-12/AgentCheck/internal/buildinfo.Date=$(DATE)

.PHONY: build install test lint web clean demo

build:
	go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/tracecheck

install:
	go install -ldflags "$(LDFLAGS)" ./cmd/tracecheck

web:
	npm ci --prefix web
	npm run build --prefix web

test:
	go test ./...

lint:
	go vet ./...

demo: build
	./bin/$(BINARY) --db .tracecheck/demo.db ingest examples/traces/support-triage.jsonl
	./bin/$(BINARY) --db .tracecheck/demo.db list
	./bin/$(BINARY) --db .tracecheck/demo.db show tr_demo_support_v1

clean:
	rm -rf bin dist .tracecheck
