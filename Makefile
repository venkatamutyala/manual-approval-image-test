GO_IMAGE   := $(shell awk '$$1 == "FROM" && $$NF == "go" {print $$2}' tools/Dockerfile)
LINT_IMAGE := $(shell awk '$$1 == "FROM" && $$NF == "lint" {print $$2}' tools/Dockerfile)
BUILDKIT_IMAGE := $(shell awk '$$1 == "FROM" && $$NF == "buildkit" {print $$2}' tools/Dockerfile)
IMAGE      := manual-approval:dev

# Bare `make` must not rewrite go.mod, go.sum or vendor/.
.DEFAULT_GOAL := build

RUN_RO := docker run --rm -v "$(CURDIR)":/src:ro -w /src \
	-v manual-approval-gomod:/go/pkg/mod -v manual-approval-gocache:/root/.cache/go-build

.PHONY: tidy
tidy:
	docker run --rm -v "$(CURDIR)":/src -w /src --user "$$(id -u):$$(id -g)" \
		-e HOME=/tmp -e GOCACHE=/tmp/gocache -e GOMODCACHE=/tmp/gomod \
		$(GO_IMAGE) sh -c 'go mod tidy && go mod vendor'

# vendor/ is what ships; go build and go mod verify never check its bytes, so re-vendor and diff.
.PHONY: tidy-check
tidy-check:
	$(RUN_RO) $(GO_IMAGE) sh -c '\
		cp -a /src /tmp/w && cd /tmp/w && go mod tidy && go mod vendor && \
		diff -u /src/go.mod go.mod && diff -u /src/go.sum go.sum && diff -ru /src/vendor vendor'

.PHONY: test
test:
	$(RUN_RO) -e GOFLAGS=-mod=vendor -e GOPROXY=off $(GO_IMAGE) \
		sh -c 'go vet ./... && go test -race -count=1 ./...'

.PHONY: lint
lint:
	$(RUN_RO) -e GOFLAGS=-mod=vendor -e GOPROXY=off -e GOLANGCI_LINT_CACHE=/tmp/lint-cache \
		$(LINT_IMAGE) golangci-lint run

.PHONY: builder
# Multi-platform builds need a docker-container builder; this makes one the default.
builder:
	docker buildx create --use --driver docker-container --driver-opt image=$(BUILDKIT_IMAGE)

.PHONY: build
build:
	docker build -t $(IMAGE) .
