##@ Code generation

export PATH := $(TOOLSBIN):$(PATH)

generate: $(GO_ENUM) $(MOCKGEN) $(MOCKERY) $(SQLC) $(STRINGER) ## Golang code generation
	GOBIN=$(TOOLSBIN) go generate ./...
	GOBIN=$(TOOLSBIN) go mod tidy
