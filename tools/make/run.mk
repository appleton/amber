##@ Running

run: ## Run a command. Usage: make run CMD=amber-helper ARGS=--help
	@test -n "$(CMD)" || { echo 'Specify CMD=amber-helper or CMD=amber'; exit 1; }
	go run -tags=fts5 ./cmd/$(CMD) $(ARGS)
