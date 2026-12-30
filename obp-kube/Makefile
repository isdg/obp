# Pure-Go build: no cgo, so the binary is static and independent of the host C toolchain.
export CGO_ENABLED := 0

ENVTEST_K8S_VERSION ?= 1.36.x

.PHONY: build test e2e vet generate manifests verify envtest-assets
build:
	go build -o bin/obp-node ./cmd/obp-node
	go build -o bin/obp-operator ./cmd/obp-operator
generate:
	go tool controller-gen object paths=./api/...
manifests:
	go tool controller-gen crd paths=./api/... output:crd:artifacts:config=config/crd/bases
	go tool controller-gen rbac:roleName=obp-operator paths=./internal/operator/... output:rbac:artifacts:config=config/rbac
# Fails when the generated code or CRDs are stale.
verify: generate manifests
	git diff --exit-code -- api config
vet:
	go vet ./...
# API tests run against a real kube-apiserver and etcd from envtest.
test:
	KUBEBUILDER_ASSETS="$$(go tool setup-envtest use $(ENVTEST_K8S_VERSION) -p path)" go test ./...
	screen/cluster_test.sh
# A real cluster of its own; needs kwokctl, kubectl and tmux.
e2e:
	screen/e2e.sh
