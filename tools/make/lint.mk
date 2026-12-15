##@ Linting and formatting

lint: go-fmt ## Check Go formatting and run static analysis
	golangci-lint run ./...

fix: go-fmt-fix ## Format Go files

go-fmt: ## Check Go formatting (run go-fmt-fix to apply)
	@unformatted=$$(gofmt -l $$(find . -name '*.go' \
		-not -path './third_party/*' \
		-not -path './pkg/camber-helper/gopls/*' \
		-not -path './pkg/camber-helper/internal/gopls/*')); \
	if [ -n "$$unformatted" ]; then \
		echo "The following files are not gofmt'd:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

go-fmt-fix: ## Fix Go formatting
	@find . -name '*.go' \
		-not -path './third_party/*' \
		-not -path './pkg/camber-helper/gopls/*' \
		-not -path './pkg/camber-helper/internal/gopls/*' \
		| xargs gofmt -w
