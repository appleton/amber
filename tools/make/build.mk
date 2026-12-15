##@ Build

build: build-helper ## Build the helper and CLI in bin/
	CGO_ENABLED=0 go build -o bin/amber ./cmd/amber

build-helper: ## Build the local helper in bin/
	scripts/build-helper.sh bin/amber-helper

build-target: ## Build a Go package. Usage: make build-target TARGET=./cmd/amber-helper
	@test -n "$(TARGET)" || { echo 'Specify TARGET=./cmd/amber-helper'; exit 1; }
	go build -tags=fts5 -o bin/ $(TARGET)

clean: ## Remove locally built executables
	rm -f bin/amber-helper bin/amber
