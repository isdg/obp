# Pure-Go build: no cgo, so the binary is static and independent of the host C toolchain.
export CGO_ENABLED := 0

ENVTEST_K8S_VERSION ?= 1.36.x

.PHONY: build test vet generate manifests verify envtest-assets
build:
	go build -o bin/orchbus-node ./cmd/orchbus-node
generate:
	go tool controller-gen object paths=./api/...
manifests:
	go tool controller-gen crd paths=./api/... output:crd:artifacts:config=config/crd/bases
# Fails when the generated code or CRDs are stale.
verify: generate manifests
	git diff --exit-code -- api config
vet:
	go vet ./...
# API tests run against a real kube-apiserver and etcd from envtest.
test:
	KUBEBUILDER_ASSETS="$$(go tool setup-envtest use $(ENVTEST_K8S_VERSION) -p path)" go test ./...
