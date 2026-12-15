##@ Dependencies

.PHONY: setup
setup: ## Install asdf tools, Rust toolchain, and UI workspace dependencies
	bash $(CURDIR)/scripts/asdf-setup.sh
	pnpm install

go_deps_sync: ## Synchronize Go module dependencies
	go mod tidy
