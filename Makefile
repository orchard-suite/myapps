SHELL := /bin/bash
VERSION := $(shell cut -d' ' -f1 VERSION)
LDFLAGS := -s -w -X main.version=$(VERSION)
IMAGE := ghcr.io/orchard-suite/myapps

.PHONY: check test build docker run land scan

# Everything that must pass before a commit.
check: scan
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "gofmt: the files above need formatting" >&2; exit 1; }
	go vet ./...
	go test ./...

test:
	go test ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/myapps ./cmd/myapps

docker:
	docker build --platform linux/amd64 -t $(IMAGE):$(VERSION) .

# A local server on :8080 (pages) and :8081 (health, telemetry relay).
# Needs ORRERY_URL and ORRERY_TOKEN. The pages want the front door's headers:
#   curl -H 'X-Forwarded-Email: user@example.com' -H 'X-Forwarded-Groups: Staff' localhost:8080/v1/apps
run: build
	./dist/myapps

# Lands on main: release-damnit runs the config's check on the tree that
# lands and signs its proof. From a worktree: make land BRANCH=<branch>.
land:
	release-damnit land $(BRANCH)

# Security flaws: the scanner reads what this change adds, and laws/caliper.yaml
# says what stops it. A machine without code-scan says so and goes on.
scan:
	@if command -v code-scan >/dev/null; then code-scan; else echo "scan: code-scan is not installed here, so the code was not scanned" >&2; fi
