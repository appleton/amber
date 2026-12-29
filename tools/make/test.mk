##@ Testing

test: ## Run Go tests
	go test -tags=fts5 ./...

test-target: ## Run tests for specific packages. Usage: make test-target TARGET=./pkg/amber-helper/...
	@test -n "$(TARGET)" || { echo 'Specify TARGET=./pkg/amber-helper/...'; exit 1; }
	go test -tags=fts5 $(TARGET)

test-ci: test test-integration ## Run unit and integration tests

test-integration: build-helper ## Include integration tests for the helper and CLI
	AMBER_HELPER_BIN="$(CURDIR)/bin/amber-helper" go test -count=1 -tags=fts5,integration -timeout=10m ./pkg/amber-helper/internal/handler ./pkg/amber-cli
