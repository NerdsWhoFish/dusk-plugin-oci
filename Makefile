BIN := dusk-plugin-oci
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)

.PHONY: build check test vet nocgo live clean

build:
	go build -ldflags '$(LDFLAGS)' -o bin/$(BIN) ./cmd/$(BIN)

check: vet nocgo test

vet:
	go vet ./...

# cgo arrives transitively and takes cross-compilation and arm64 with it, so it
# is checked rather than assumed.
nocgo:
	CGO_ENABLED=0 go build ./...

test:
	go test -race ./...

# Against a real registry, because the auth challenge, the tag ordering and the
# shape of an index all vary by vendor and no fake proves any of them. Skipped
# without a target.
live:
	OCI_REGISTRY=$(OCI_REGISTRY) OCI_REPOSITORIES=$(OCI_REPOSITORIES) \
	OCI_USERNAME=$(OCI_USERNAME) OCI_PASSWORD=$(OCI_PASSWORD) \
	go test -run TestLive -v ./pkg/registry

clean:
	rm -rf bin
