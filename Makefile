.PHONY: build build-helper build-target clean run test test-target test-ci test-integration
.PHONY: go_deps_sync generate tools lint fix go-fmt go-fmt-fix help
.DEFAULT_GOAL:=help

include tools/make/tools.mk
include tools/make/dependencies.mk
include tools/make/generate.mk
include tools/make/lint.mk
include tools/make/build.mk
include tools/make/test.mk
include tools/make/run.mk
include tools/make/help.mk

CMD?=$(ACMD)
ARGS?=
