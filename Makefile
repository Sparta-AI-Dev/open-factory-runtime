.PHONY: build test check demo dist test-dist
build:
	go build -trimpath -o bin/ofr ./cmd/ofr
test:
	go test ./...
check:
	go vet ./...
	go test -race ./...
demo: build
	bin/ofr run --ephemeral -f examples/hello-world "Review this change"

VERSION ?= dev
dist:
	sh scripts/package.sh "$(VERSION)"
test-dist: dist
	sh scripts/test-install.sh "$(VERSION)"
