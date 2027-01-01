GO        ?= go
IMAGE     ?= ghcr.io/wolfscastlede/cert-manager-webhook-domain-reseller-api
VERSION   ?= dev
CHART     := deploy/cert-manager-webhook-domain-reseller-api
OUT       := _out
K8S_VER   ?= 1.34.x
SECRET    := testdata/domain-reseller-api/api-key.yaml

.PHONY: build test vet image chart-lint chart-render test-conformance clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o webhook .

test:
	$(GO) test -race -count=1 ./...

vet:
	$(GO) vet ./...
	$(GO) vet -tags conformance ./...

image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) .

chart-lint:
	helm lint $(CHART)

chart-render:
	helm template drapi-webhook $(CHART) --namespace cert-manager

# cert-manager's DNS-01 conformance suite against the real API.
# Requires TEST_ZONE_NAME (with trailing dot) and DRAPI_API_KEY (live key,
# managed DNS enabled for the zone). The generated Secret is removed afterwards.
test-conformance: $(OUT)/envtest
	@test -n "$(TEST_ZONE_NAME)" || (echo "TEST_ZONE_NAME is required, e.g. example.com." && exit 1)
	@test -n "$(DRAPI_API_KEY)" || (echo "DRAPI_API_KEY is required" && exit 1)
	@printf 'apiVersion: v1\nkind: Secret\nmetadata:\n  name: domain-reseller-api\ntype: Opaque\nstringData:\n  api-key: "%s"\n' "$(DRAPI_API_KEY)" > $(SECRET)
	TEST_ASSET_ETCD=$$(cat $(OUT)/envtest)/etcd \
	TEST_ASSET_KUBE_APISERVER=$$(cat $(OUT)/envtest)/kube-apiserver \
	TEST_ASSET_KUBECTL=$$(cat $(OUT)/envtest)/kubectl \
	TEST_ZONE_NAME=$(TEST_ZONE_NAME) \
		$(GO) test -tags conformance -count=1 -v -run TestRunsSuite . ; \
		status=$$?; rm -f $(SECRET); exit $$status

$(OUT)/envtest:
	@mkdir -p $(OUT)
	$(GO) run sigs.k8s.io/controller-runtime/tools/setup-envtest@latest use $(K8S_VER) --bin-dir $(CURDIR)/$(OUT) -p path > $@

clean:
	rm -rf $(OUT) webhook
