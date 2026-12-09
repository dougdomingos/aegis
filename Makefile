.PHONY: init proto openapi tests coverage test-report e2e vm-up vm-test vm-down vm-clean build tls-certs help

# TEST_PACKAGES declares which packages should be executed for tests, keeping
# untested packages out of the coverage profile.
TEST_PACKAGES = ./internal/orchestrator/store \
	./internal/common/rules \
	./internal/common/propagation \
	./internal/orchestrator/api/grpcserver \
	./internal/sentinel/propagation \
	./internal/orchestrator/service \
	./internal/orchestrator/metrics \
	./internal/orchestrator/config \
	./internal/orchestrator/auth \
	./internal/common/auth \
	./internal/orchestrator/api \
	./internal/sentinel/config \
	./internal/sentinel/heartbeat \
	./internal/sentinel/identity \
	./internal/sentinel/client \
	./internal/sentinel/filtering \
	./internal/sentinel/hostresolve \
	./internal/sentinel/filtering/nftables \
	./internal/sentinel/filtering/dnsserver \
	./internal/orchestrator/infra/migrations \
	./internal/orchestrator/infra/query \
	./internal/orchestrator/api/handler \
	./internal/orchestrator/api/utils \
	./internal/orchestrator/infra/discovery

# TLS_OUT is where `make tls-certs` writes the CA and the Orchestrator
# certificate, TLS_SAN lists the certificate's subject alternative names and
# TLS_DAYS sets the Orchestrator certificate validity.
TLS_OUT ?= secrets/tls
TLS_SAN ?=
TLS_DAYS ?= 825

init: ## Install utility tools for development lifecycle
	go install github.com/evilmartians/lefthook@latest
	go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest
	go install github.com/dougdomingos/test-prettify@latest
	go install golang.org/x/tools/cmd/goimports@latest
	go install github.com/swaggo/swag/v2/cmd/swag@v2.0.0-rc6
	go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
	go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest
	lefthook install

proto: ## Generate gRPC code from the propagation proto contract
	@mkdir -p pkg/pb
	protoc --proto_path=proto \
		--go_out=pkg/pb --go_opt=paths=source_relative \
		--go-grpc_out=pkg/pb --go-grpc_opt=paths=source_relative \
		proto/propagation.proto

openapi: ## Generate the Orchestrator OpenAPI spec from handler annotations
	@swag init --v3.1 -q -g cmd/orchestrator/main.go -d ./ --parseInternal \
		--outputTypes yaml -o collections/orchestrator
	@mv collections/orchestrator/swagger.yaml collections/orchestrator/openapi.yml

build: proto ## Build both binaries into ./bin
	@mkdir -p bin
	@go build -o bin/aegis-orchestrator ./cmd/orchestrator
	@go build -o bin/aegis-sentinel ./cmd/sentinel

tests: proto ## Run all tests and report errors only
	@go test -short $(TEST_PACKAGES)

coverage: proto ## Run all tests and compute coverage
	@go test -v -coverprofile=coverage.out $(TEST_PACKAGES)
	@go tool cover -func=coverage.out

test-report: proto ## Run all tests and yield report as HTML
	@go test -v -json -coverprofile=coverage.out $(TEST_PACKAGES) | test-prettify --cov-prof coverage.out

e2e: proto ## Run the end-to-end suite with Testcontainers (requires Docker)
	@go test -tags e2e -timeout 30m -v ./e2e/containers/...

vm-up: ## Provision the KVM lab (first run downloads and builds the base image)
	@e2e/vm/scripts/up.sh

vm-test: proto ## Run the filtering suite against the KVM lab
	@e2e/vm/scripts/check-build.sh
	@go test -tags vm -count=1 -p 1 -timeout 30m -v ./e2e/vm/...

vm-down: ## Remove the KVM lab, keeping the cached base image
	@e2e/vm/scripts/down.sh

vm-clean: ## Remove the KVM lab, the base image and the storage pool
	@e2e/vm/scripts/clean.sh

tls-certs: ## Generate the lab CA (if missing) and an Orchestrator certificate (TLS_SAN=IP:10.0.0.5,DNS:name)
	@set -e; \
	if [ -z "$(TLS_SAN)" ]; then \
		echo 'usage: make tls-certs TLS_SAN=IP:<addr>[,DNS:<name>]'; \
		exit 1; \
	fi; \
	mkdir -p "$(TLS_OUT)"; \
	umask 077; \
	if [ -f "$(TLS_OUT)/ca.pem" ] && [ ! -f "$(TLS_OUT)/ca.key" ]; then \
		echo '$(TLS_OUT)/ca.key is missing: restore it to re-issue, or remove ca.pem to start a new CA (every Sentinel must then get the new ca.pem)'; \
		exit 1; \
	fi; \
	if [ -f "$(TLS_OUT)/ca.key" ] && [ ! -f "$(TLS_OUT)/ca.pem" ]; then \
		echo '$(TLS_OUT)/ca.pem is missing: restore it to re-issue, or remove ca.key to start a new CA (every Sentinel must then get the new ca.pem)'; \
		exit 1; \
	fi; \
	if [ ! -f "$(TLS_OUT)/ca.pem" ]; then \
		openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
			-keyout "$(TLS_OUT)/ca.key" -out "$(TLS_OUT)/ca.pem" -days 3650 \
			-subj "/CN=Aegis Lab CA" \
			-addext basicConstraints=critical,CA:TRUE \
			-addext keyUsage=critical,keyCertSign,cRLSign; \
	fi; \
	rm -f "$(TLS_OUT)/server.key" "$(TLS_OUT)/server.pem"; \
	openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
		-keyout "$(TLS_OUT)/server.key" -out "$(TLS_OUT)/server.csr" \
		-subj "/CN=aegis-orchestrator" \
		-addext "subjectAltName=$(TLS_SAN)" \
		-addext extendedKeyUsage=serverAuth; \
	openssl x509 -req -in "$(TLS_OUT)/server.csr" \
		-CA "$(TLS_OUT)/ca.pem" -CAkey "$(TLS_OUT)/ca.key" \
		-set_serial 0x$$(openssl rand -hex 16) -days $(TLS_DAYS) \
		-copy_extensions copyall -out "$(TLS_OUT)/server.pem"; \
	rm "$(TLS_OUT)/server.csr"; \
	chmod 600 "$(TLS_OUT)/ca.key"; \
	chmod 640 "$(TLS_OUT)/server.key"; \
	chmod 644 "$(TLS_OUT)/ca.pem" "$(TLS_OUT)/server.pem"; \
	echo; \
	echo 'Orchestrator: set AEGIS_TLS_CERT=$(TLS_OUT)/server.pem and AEGIS_TLS_KEY=$(TLS_OUT)/server.key'; \
	echo 'Sentinels:    copy $(TLS_OUT)/ca.pem to each endpoint and set tls_ca_path to it'; \
	echo 'Move $(TLS_OUT)/ca.key offline: it is only needed to issue new certificates'

help: ## Show help for each make command
	@echo 'Makefile commands:'
	@grep -E '^[a-zA-Z0-9_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2}'
