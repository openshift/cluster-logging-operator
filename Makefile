
# Define the target to run if make is called with no arguments.
.PHONY: default
default: pre-commit

export LOG_LEVEL?=9
export KUBECONFIG?=$(HOME)/.kube/config

export GOBIN=$(CURDIR)/bin
export PATH:=$(GOBIN):$(PATH)

include .bingo/Variables.mk

export GOTOOLCHAIN=auto
export GOROOT=$(shell go env GOROOT)
export GOFLAGS=
export GO111MODULE=on
export GODEBUG=x509ignoreCN=0

# Set variables from environment or hard-coded default
export OPERATOR_NAME=cluster-logging-operator
export CURRENT_BRANCH=$(or $(shell git rev-parse --abbrev-ref HEAD 2> /dev/null),no-branch)
export IMAGE_TAG?=127.0.0.1:5000/openshift/origin-$(OPERATOR_NAME):$(CURRENT_BRANCH)

export LOGGING_VERSION?=6.8
export VERSION=$(LOGGING_VERSION).0
export NAMESPACE?=openshift-logging
export LOKI_OPERATOR_CHANNEL?=stable-6.7

IMAGE_LOGGING_VECTOR?=quay.io/openshift-logging/vector:v0.54.0
IMAGE_VECTOR_RECEIVER?=quay.io/openshift-logging/vector:v0.54.0-devel
IMAGE_LOGFILEMETRICEXPORTER?=quay.io/openshift-logging/log-file-metric-exporter:latest
IMAGE_LOGGING_EVENTROUTER?=quay.io/openshift-logging/eventrouter:v0.5.0
IMAGE_TLS_SCANNER?=quay.io/openshift/tls-scanner:latest

REPLICAS?=0
export E2E_TEST_EXCLUDES?=flowcontrol
export CLF_TEST_INCLUDES?=

.PHONY: force

.PHONY: tools
tools: $(BINGO) $(GOLANGCI_LINT) $(JUNITREPORT) $(OPERATOR_SDK) $(OPM) $(KUSTOMIZE) $(CONTROLLER_GEN) $(GEN_CRD_API_REFERENCE_DOCS) $(GOVULNCHECK)

.PHONY: pre-commit
# Should pass when run before commit.
pre-commit: clean bundle check docs

.PHONY: check
# check health of the code:
# - Update generated code
# - Build all code and test
# - Run lint, automatically fix trivial issues
# - Run unit tests
#
check: build compile-tests bin/forwarder-generator bin/cluster-logging-operator bin/functional-benchmarker lint test-unit

# Compile all tests and code but don't run the tests.
compile-tests: generate
	go test ./test/... -run NONE > /dev/null

.PHONY: ci-check
# CI calls ci-check first.
ci-check: check
	@echo
	@git diff-index --name-status --exit-code HEAD || { \
		printf '\nerror: files changed during "make check", not up-to-date\n\n' ; \
		exit 1 ; \
	}

# .target is used to hold timestamp files to avoid un-necessary rebuilds. Do NOT check in.
.target:
	mkdir -p .target

# Note: Go has built-in build caching, so always run `go build`.
# It will do a better job than using source dependencies to decide if we need to build.

.PHONY: bin/functional-benchmarker
bin/functional-benchmarker:
	go build $(BUILD_OPTS) -o $@ ./internal/cmd/functional-benchmarker

.PHONY: bin/forwarder-generator
bin/forwarder-generator:
	go build $(BUILD_OPTS) -o $@ ./internal/cmd/forwarder-generator

.PHONY: bin/cluster-logging-operator
bin/cluster-logging-operator:
	go build $(BUILD_OPTS) -o $@ ./cmd

bin/must-gather:
	go build $(BUILD_OPTS) -o $@ ./must-gather/cmd

.PHONY: must-gather
must-gather: bin/must-gather

.PHONY: openshift-client
openshift-client:
	@type -p oc > /dev/null || bash hack/get-openshift-client.sh

.PHONY: build
build: bin/cluster-logging-operator bin/must-gather

.PHONY: build-debug
build-debug:
	$(MAKE) build BUILD_OPTS='-gcflags=all="-N -l"'

docs: docs/reference/operator/api_observability_v1.adoc docs/reference/operator/api_logging_v1alpha1.adoc docs/reference/datamodels/viaq/v1.adoc
.PHONY: docs

.PHONY: docs-spell-check
docs-spell-check:
	podman run --rm -v $(PWD):/workdir:z registry.access.redhat.com/ubi9/python-312:latest sh -c 'pip install --quiet codespell && codespell /workdir/docs/ -I /workdir/.codespellignore'

docs/reference/operator/api_observability_v1.adoc: $(GEN_CRD_API_REFERENCE_DOCS)
	$(GEN_CRD_API_REFERENCE_DOCS) -api-dir "github.com/openshift/cluster-logging-operator/api" -config "$(PWD)/config/docs/config_observability_v1.json" -template-dir "$(PWD)/config/docs/templates/apis/asciidoc" -out-file "$(PWD)/$@"
	@perl hack/fix-asciidoc.pl "$(PWD)/$@"
.PHONY: docs/reference/operator/api_observability_v1.adoc

docs/reference/operator/api_logging_v1alpha1.adoc: $(GEN_CRD_API_REFERENCE_DOCS)
	$(GEN_CRD_API_REFERENCE_DOCS) -api-dir "github.com/openshift/cluster-logging-operator/api" -config "$(PWD)/config/docs/config_logging_v1alpha1.json" -template-dir "$(PWD)/config/docs/templates/apis/asciidoc" -out-file "$(PWD)/$@"
	@perl hack/fix-asciidoc.pl "$(PWD)/$@"
.PHONY: docs/reference/operator/api_observability_v1.adoc

docs/reference/datamodels/viaq/v1.adoc: $(GEN_CRD_API_REFERENCE_DOCS)
	$(GEN_CRD_API_REFERENCE_DOCS) -api-dir "github.com/openshift/cluster-logging-operator/internal/datamodels/viaq/v1" -config "$(PWD)/config/docs/config_observability_v1.json" -template-dir "$(PWD)/config/docs/templates/datamodels/asciidoc" -out-file "$(PWD)/$@"
	@perl hack/fix-asciidoc.pl "$(PWD)/$@"
.PHONY: docs/reference/datamodels/viaq/v1.adoc

# Run the CLO locally - see HACKING.md
RUN_CMD?=go run

.PHONY: run
run:
	@ls ./bundle/manifests/logging.openshift.io_*.yaml | xargs -n1 oc apply -f
	@mkdir -p $(CURDIR)/tmp
	LOG_LEVEL=$(LOG_LEVEL) \
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	RELATED_IMAGE_LOG_FILE_METRIC_EXPORTER=$(IMAGE_LOGFILEMETRICEXPORTER) \
	OPERATOR_NAME=$(OPERATOR_NAME) \
	WATCH_NAMESPACE="" \
	KUBERNETES_CONFIG=$(KUBECONFIG) \
	WORKING_DIR=$(CURDIR)/tmp \
	$(RUN_CMD) cmd/main.go

.PHONY: run-debug
run-debug:
	$(MAKE) run RUN_CMD='dlv debug'

.PHONY: scale-cvo
scale-cvo:
	@oc -n openshift-cluster-version scale deployment/cluster-version-operator --replicas=$(REPLICAS)

.PHONY: scale-olm
scale-olm:
	@oc -n openshift-operator-lifecycle-manager scale deployment/olm-operator --replicas=$(REPLICAS)

.PHONY: clean
clean:
	rm -rf bin/cluster-logging-operator bin/forwarder-generator bin/functional-benchmarker bin/must-gather tmp _output .target .cache
	find -name .kube | xargs rm -rf

spotless: clean
	go clean -cache -testcache

ifeq ($(shell uname -sm),Darwin arm64)
DOCKERFILE?=Dockerfile.macos-dev
else
DOCKERFILE?=Dockerfile
endif

.PHONY: image
image: .target/image
.target/image: .target $(GEN_TIMESTAMP) $(shell find must-gather version bundle .bingo api internal -type f 2>/dev/null) $(DOCKERFILE)  go.mod go.sum
	podman build -t $(IMAGE_TAG) . -f $(DOCKERFILE)
	touch $@

# Notes:
# - override the .cache dir for CI, where $HOME/.cache may not be writable.
# - don't run with --fix in CI, complain about everything. Do try to auto-fix outside of CI.
export GOLANGCI_LINT_CACHE=$(CURDIR)/.cache
lint:  $(GOLANGCI_LINT) lint-repo
	$(GOLANGCI_LINT) run --color=never  --timeout=3m $(if $(CI),,--fix)
.PHONY: lint

.PHONY: vulncheck
vulncheck: $(GOVULNCHECK)
	@echo "Checking for vulnerabilities..."
	@vuln_output=$$($(GOVULNCHECK) ./... 2>&1); \
	vuln_status=$$?; \
	if [ $$vuln_status -ne 0 ]; then \
		total_vulns=$$(echo "$$vuln_output" | grep "Your code is affected by" | sed -E 's/.*affected by ([0-9]+).*/\1/' || echo "0"); \
		fixable_vulns=$$(echo "$$vuln_output" | grep "Fixed in:" | grep -v "N/A" | wc -l | tr -d ' ' || echo "0"); \
		if [ -n "$$total_vulns" ] && [ "$$total_vulns" != "0" ]; then \
			printf "\033[1;33mwarning: %s vulnerabilities found, %s can be fixed\033[0m\n" "$$total_vulns" "$$fixable_vulns"; \
			printf "\033[0;33m         Run 'govulncheck -show color,verbose ./...' for details\033[0m\n"; \
			if [ "$$fixable_vulns" != "0" ]; then \
				exit 1; \
			fi; \
		else \
			echo "No vulnerabilities found"; \
		fi; \
	else \
		echo "No vulnerabilities found"; \
	fi

.PHONY: lint-repo
lint-repo:
	@hack/run-linter

.PHONY: fmt
fmt:
	@echo gofmt		# Show progress, real gofmt line is too long
	find version test internal api -name '*.go' | xargs gofmt -s -l -w

# Do all code/CRD generation at once, with timestamp file to check out-of-date.
GEN_TIMESTAMP=.target/codegen
generate: $(GEN_TIMESTAMP)
$(GEN_TIMESTAMP): $(shell find api -name '*.go')  $(OPERATOR_SDK) $(CONTROLLER_GEN) $(KUSTOMIZE) .target
	@$(CONTROLLER_GEN) object paths="./api/observability/..."
	@$(CONTROLLER_GEN) object paths="./api/logging/v1alpha1"
	@$(CONTROLLER_GEN) crd:crdVersions=v1 rbac:roleName=cluster-logging-operator paths="./api/observability/..." output:crd:artifacts:config=config/crd/bases
	@$(CONTROLLER_GEN) crd:crdVersions=v1 rbac:roleName=cluster-logging-operator paths="./api/logging/v1alpha1" output:crd:artifacts:config=config/crd/bases
	printf 'package version\n\nvar Version = "%s"\n' "$(or $(CI_CONTAINER_VERSION),$(VERSION))" > version/version.go
	@$(MAKE) fmt
	@touch $@

.PHONY: regenerate
regenerate: $(OPERATOR_SDK) $(CONTROLLER_GEN) $(KUSTOMIZE)
	@rm -f $(GEN_TIMESTAMP)
	@$(MAKE) generate

.PHONY: deploy-image
deploy-image: .target/image
	hack/deploy-image.sh

.PHONY: deploy
deploy: deploy-cluster-logging-operator

.PHONY: deploy-cluster-logging-operator
deploy-cluster-logging-operator: deploy-image deploy-catalog install

.PHONY: install
install:
	IMAGE_CLUSTER_LOGGING_OPERATOR=image-registry.openshift-image-registry.svc:5000/openshift/origin-cluster-logging-operator:$(CURRENT_BRANCH) \
	$(MAKE) cluster-logging-operator-install

.PHONY: deploy-catalog
deploy-catalog:
	LOCAL_IMAGE_CLUSTER_LOGGING_OPERATOR_REGISTRY=127.0.0.1:5000/openshift/cluster-logging-operator-registry:$(CURRENT_BRANCH) \
	$(MAKE) cluster-logging-catalog-build
	IMAGE_CLUSTER_LOGGING_OPERATOR_REGISTRY=image-registry.openshift-image-registry.svc:5000/openshift/cluster-logging-operator-registry:$(CURRENT_BRANCH) \
	IMAGE_CLUSTER_LOGGING_OPERATOR=image-registry.openshift-image-registry.svc:5000/openshift/origin-cluster-logging-operator:$(CURRENT_BRANCH) \
	$(MAKE) cluster-logging-catalog-deploy

# NOTE: you can run tests directly using `go test` as follows:
#   env $(make -s test-env) go test ./my/packages
test-env: ## Echo test environment, useful for running tests outside of the Makefile.
	@echo \
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) \
	RELATED_IMAGE_LOG_FILE_METRIC_EXPORTER=$(IMAGE_LOGFILEMETRICEXPORTER) \
	IMAGE_TLS_SCANNER=$(IMAGE_TLS_SCANNER) \

.PHONY: test-functional
test-functional: test-functional-benchmarker-vector
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) \
	RELATED_IMAGE_LOG_FILE_METRIC_EXPORTER=$(IMAGE_LOGFILEMETRICEXPORTER) \
	go test -race \
		./test/functional/... \
		-ginkgo.no-color -timeout=40m -ginkgo.poll-progress-after='45s'

.PHONY: test-helpers
test-helpers:
	go test -race \
		./test/helpers/... \
		-ginkgo.no-color -timeout=40m -ginkgo.poll-progress-after='45s'

.PHONY: test-benchmark
test-benchmark: ## Run the viaq v1 benchmark suites against a cluster: the single-container ceiling ladder, then the horizontal load-division sweep. Requires oc credentials; tune with BENCHMARK_* env vars (see test/benchmark/readme.md).
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) \
	RUN_BENCHMARK_TESTS=true \
	go test -v ./test/benchmark/singlecontainer/ \
		-timeout=90m -ginkgo.timeout=90m -ginkgo.no-color -ginkgo.poll-progress-after=10m
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) \
	RUN_BENCHMARK_TESTS=true \
	go test -v ./test/benchmark/horizontal/ \
		-timeout=90m -ginkgo.timeout=90m -ginkgo.no-color -ginkgo.poll-progress-after=10m

.PHONY: test-benchmark-regression
test-benchmark-regression: ## Run the viaq v1 regression gate against a cluster: compares a run with test/benchmark/baseline/viaq-v1.json and fails on regressions. BENCHMARK_REGENERATE_BASELINE=true rewrites the baseline instead. Requires oc credentials (see test/benchmark/readme.md).
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) \
	RUN_BENCHMARK_TESTS=true \
	go test -v ./test/benchmark/regression/ \
		-timeout=180m -ginkgo.timeout=180m -ginkgo.no-color -ginkgo.poll-progress-after=10m

.PHONY: test-forwarder-generator
test-forwarder-generator: bin/forwarder-generator
	WATCH_NAMESPACE=openshift-logging bin/forwarder-generator --file hack/clusterlogforwarder/logforwarder.yaml > /dev/null

test-functional-benchmarker-vector: bin/functional-benchmarker
	@rm -rf /tmp/benchmark-test-vector
	@out=$$(RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) bin/functional-benchmarker --image=$(IMAGE_LOGGING_VECTOR) --artifact-dir=/tmp/benchmark-test-vector 2>&1); if [ "$$?" != "0" ] ; then echo "$$out"; exit 1; fi

.PHONY: test-unit
test-unit: test-forwarder-generator test-unit-api
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) \
	RELATED_IMAGE_LOG_FILE_METRIC_EXPORTER=$(IMAGE_LOGFILEMETRICEXPORTER) \
	go test -coverprofile=test.cov -race ./api/... ./internal/... `go list ./test/... | grep -Ev 'test/(e2e|functional|framework|client|helpers)'`

.PHONY: test-unit-api
test-unit-api:
	@cd ./api/observability && go test -coverprofile=test.cov ./...

# Validates the protected-SA ValidatingAdmissionPolicies' CEL against a real
# kube-apiserver via envtest (no cluster needed). setup-envtest downloads the
# apiserver/etcd binaries; its version tracks controller-runtime (release-0.23).
# The admission suite skips these specs when KUBEBUILDER_ASSETS is unset, so
# test-unit is unaffected.
ENVTEST_K8S_VERSION ?= 1.31.0
.PHONY: test-admission-envtest
test-admission-envtest:
	KUBEBUILDER_ASSETS="$$(go run sigs.k8s.io/controller-runtime/tools/setup-envtest@release-0.23 use $(ENVTEST_K8S_VERSION) -p path)" \
	go test -count=1 -run TestAdmission ./internal/admission/...

.PHONY: coverage
coverage: test-unit
	go tool cover -html=test.cov -o $${ARTIFACTS_DIR:-.}/coverage.html

.PHONY: test-cluster
test-cluster:
	go test  -cover -race ./test/... -- -root=$(CURDIR)

# Generate bundle manifests and metadata, then validate generated files.
BUNDLE_VERSION?=$(VERSION)
CHANNEL=stable-${LOGGING_VERSION}
BUNDLE_CHANNELS := --channels=$(CHANNEL)
BUNDLE_DEFAULT_CHANNEL := --default-channel=$(CHANNEL)
BUNDLE_METADATA_OPTS ?= $(BUNDLE_CHANNELS) $(BUNDLE_DEFAULT_CHANNEL)

# BUNDLE_GEN_FLAGS are the flags passed to the operator-sdk generate bundle command
BUNDLE_GEN_FLAGS ?= -q --overwrite --version $(BUNDLE_VERSION) $(BUNDLE_METADATA_OPTS)

# USE_IMAGE_DIGESTS defines if images are resolved via tags or digests
# You can enable this value if you would like to use SHA Based Digests
# To enable set flag to true
USE_IMAGE_DIGESTS ?= false
ifeq ($(USE_IMAGE_DIGESTS), true)
    BUNDLE_GEN_FLAGS += --use-image-digests
endif

.PHONY: bundle
bundle: $(GEN_TIMESTAMP) $(KUSTOMIZE) $(find config -name *.yaml) ## Generate operator bundle.
	$(OPERATOR_SDK) generate kustomize manifests -q
	$(KUSTOMIZE) build config/manifests | $(OPERATOR_SDK) generate bundle $(BUNDLE_GEN_FLAGS)
	hack/revert-bundle.sh
	MANIFEST_VERSION=${LOGGING_VERSION} CHANNELS=${CHANNELS} DEFAULT_CHANNEL=${DEFAULT_CHANNEL} hack/generate-bundle.sh
	$(OPERATOR_SDK) bundle validate ./bundle
	@touch $@

.PHONY: clean-bundle
clean-bundle: $(OPERATOR_SDK)
	$(OPERATOR_SDK) cleanup --delete-all cluster-logging

WATCH_EVENTS=oc get events -A --watch-only& trap "kill %%" EXIT;
WAIT_FOR_OPERATOR=oc wait -n $(NAMESPACE) --for=condition=available deployment/cluster-logging-operator

.PHONY: namespace
namespace:
	echo '{"apiVersion": "v1", "kind": "Namespace","metadata":{"name":"$(NAMESPACE)","labels":{"openshift.io/cluster-monitoring":"true"}}}' | oc apply -f -

.PHONY: apply
apply: namespace $(OPERATOR_SDK) ## Install kustomized resources directly to the cluster.
	$(OPERATOR_SDK) generate kustomize manifests -q
	$(WATCH_EVENTS) $(KUSTOMIZE) build config/manifests | oc apply -f -; $(WAIT_FOR_OPERATOR)

.PHONY: test-upgrade
test-upgrade: $(JUNITREPORT)
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) \
	RELATED_IMAGE_LOG_FILE_METRIC_EXPORTER=$(IMAGE_LOGFILEMETRICEXPORTER) \
	IMAGE_LOGGING_EVENTROUTER=$(IMAGE_LOGGING_EVENTROUTER) \
	exit 0

.PHONY: test-e2e-from-ci-bundle
test-e2e-from-ci-bundle: $(JUNITREPORT)
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) \
	RELATED_IMAGE_LOG_FILE_METRIC_EXPORTER=$(IMAGE_LOGFILEMETRICEXPORTER) \
	IMAGE_LOGGING_EVENTROUTER=$(IMAGE_LOGGING_EVENTROUTER) \
	IMAGE_TLS_SCANNER=$(IMAGE_TLS_SCANNER) \
	LOG_LEVEL=3 hack/test-e2e-from-ci-bundle.sh

.PHONY: test-e2e
test-e2e: $(JUNITREPORT)
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) \
	RELATED_IMAGE_LOG_FILE_METRIC_EXPORTER=$(IMAGE_LOGFILEMETRICEXPORTER) \
	IMAGE_LOGGING_EVENTROUTER=$(IMAGE_LOGGING_EVENTROUTER) \
	IMAGE_TLS_SCANNER=$(IMAGE_TLS_SCANNER) \
	EXCLUDES="$(E2E_TEST_EXCLUDES)" CLF_EXCLUDES="$(CLF_TEST_EXCLUDES)" LOG_LEVEL=3 hack/test-e2e-olm.sh

.PHONY: test-e2e-local
test-e2e-local: $(JUNITREPORT) deploy-image
	LOG_LEVEL=3 \
	LOKI_OPERATOR_CHANNEL=$(LOKI_OPERATOR_CHANNEL) \
	RELATED_IMAGE_VECTOR=$(IMAGE_LOGGING_VECTOR) \
	IMAGE_VECTOR_RECEIVER=$(IMAGE_VECTOR_RECEIVER) \
	RELATED_IMAGE_LOG_FILE_METRIC_EXPORTER=$(IMAGE_LOGFILEMETRICEXPORTER) \
	IMAGE_LOGGING_EVENTROUTER=$(IMAGE_LOGGING_EVENTROUTER) \
	IMAGE_TLS_SCANNER=$(IMAGE_TLS_SCANNER) \
	CLF_INCLUDES=$(CLF_TEST_INCLUDES) \
	EXCLUDES=$(E2E_TEST_EXCLUDES) \
	IMAGE_CLUSTER_LOGGING_OPERATOR=image-registry.openshift-image-registry.svc:5000/openshift/origin-cluster-logging-operator:$(CURRENT_BRANCH) \
	IMAGE_CLUSTER_LOGGING_OPERATOR_REGISTRY=image-registry.openshift-image-registry.svc:5000/openshift/cluster-logging-operator-registry:$(CURRENT_BRANCH) \
	hack/test-e2e-olm.sh

.PHONY: test-e2e-clo-metric
test-e2e-clo-metric:
	test/e2e/telemetry/clometrics_test.sh

.PHONY: undeploy
undeploy:
	hack/undeploy.sh

.PHONY: redeploy
redeploy:
	$(MAKE) undeploy
	$(MAKE) deploy

.PHONY: undeploy-all
undeploy-all: undeploy

.PHONY: cluster-logging-catalog
cluster-logging-catalog: cluster-logging-catalog-build cluster-logging-catalog-deploy

.PHONY: cluster-logging-cleanup
cluster-logging-cleanup: cluster-logging-operator-uninstall cluster-logging-catalog-uninstall

# olm_deploy targets excluded if olm_deploy does not exist - e.g. during image build.
ifneq ($(wildcard olm_deploy),)

.PHONY: cluster-logging-catalog-build
# builds an operator-registry image containing the cluster-logging operator
cluster-logging-catalog-build: .target/cluster-logging-catalog-build
.target/cluster-logging-catalog-build: $(shell find olm_deploy -type f)
	olm_deploy/scripts/catalog-build.sh
	touch $@

.PHONY: cluster-logging-catalog-deploy
# deploys the operator registry image and creates a catalogsource referencing it
cluster-logging-catalog-deploy: $(shell find olm_deploy -type f)
	olm_deploy/scripts/catalog-deploy.sh

.PHONY: cluster-logging-catalog-uninstall
# deletes the catalogsource and catalog namespace
cluster-logging-catalog-uninstall:
	olm_deploy/scripts/catalog-uninstall.sh

.PHONY: cluster-logging-operator-install
# installs the cluster-logging operator from the deployed operator-registry/catalogsource.
cluster-logging-operator-install:
	olm_deploy/scripts/operator-install.sh

.PHONY: cluster-logging-operator-uninstall
# uninstalls the cluster-logging operator
cluster-logging-operator-uninstall:
	olm_deploy/scripts/operator-uninstall.sh

endif # ($(wildcard olm_deploy),)

#
# Targets for installing the operator to a cluster using operator-sdk run bundle
#
#  - it uses two image repositories: one for the operator and one for the bundle
#  - version is automatically generated using date and git commit-hash (override using OLM_VERSION)
#  - the namespace is not automatically created
#  - supports upgrades of the operator (olm-deploy followed by olm-upgrade) similar to normal user operation
#

REGISTRY_BASE ?= $(error REGISTRY_BASE needs to be set for the olm- targets to work)
REPOSITORY_BASE ?= $(REGISTRY_BASE)/cluster-logging-operator
DEV_VERSION := 0.0.1$(shell date +%m%d%H%M)-$(shell git rev-parse --short HEAD)
OLM_VERSION ?= $(DEV_VERSION)
OPERATOR_IMAGE ?= $(REPOSITORY_BASE):$(OLM_VERSION)
BUNDLE_IMAGE ?= $(REPOSITORY_BASE)-bundle:$(OLM_VERSION)

.PHONY: olm-custom-version
olm-custom-version: $(KUSTOMIZE)
	cd config/manager && $(KUSTOMIZE) edit set image controller=$(OPERATOR_IMAGE)
	$(MAKE) bundle VERSION=$(OLM_VERSION)

.PHONY: olm-bundle-build
olm-bundle-build: olm-custom-version
	podman build -t $(BUNDLE_IMAGE) -f bundle.Dockerfile .

.PHONY: olm-bundle-push
olm-bundle-push: olm-bundle-build
	podman push $(BUNDLE_IMAGE)

.PHONY: olm-operator-build
olm-operator-build:
	podman build -t $(OPERATOR_IMAGE) .

.PHONY: olm-operator-push
olm-operator-push: olm-operator-build
	podman push $(OPERATOR_IMAGE)

.PHONY: olm-deploy
olm-deploy: $(OPERATOR_SDK) olm-bundle-push olm-operator-push
	$(OPERATOR_SDK) run bundle -n $(NAMESPACE) --install-mode AllNamespaces $(BUNDLE_IMAGE)

.PHONY: olm-upgrade
olm-upgrade: $(OPERATOR_SDK) olm-bundle-push olm-operator-push
	$(OPERATOR_SDK) run bundle-upgrade -n $(NAMESPACE) $(BUNDLE_IMAGE)

.PHONY: olm-undeploy
olm-undeploy: $(OPERATOR_SDK)
	$(OPERATOR_SDK) cleanup -n $(NAMESPACE) cluster-logging
