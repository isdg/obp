# Pure-Go build: no cgo, so the binary is static and independent of the host C toolchain.
export CGO_ENABLED := 0

.PHONY: build test vet
build:
	go build -o bin/orchbus-node ./cmd/orchbus-node
test:
	go test ./...
vet:
	go vet ./...
