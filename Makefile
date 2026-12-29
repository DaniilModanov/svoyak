# Проверки проекта. `make check` — то, что нужно прогнать перед коммитом;
# CI должен вызывать эти же цели, чтобы локально и в CI было одно и то же.

GO ?= go

# Инструменты закреплены по версии и запускаются через `go run`: ставить их
# отдельно не нужно, в go.mod они не попадают, локально и в CI версия одна.
GOLANGCI_LINT_VERSION := v2.16.0
GOVULNCHECK_VERSION := v1.11.0
GOLANGCI_LINT := $(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GOVULNCHECK := $(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

.PHONY: check lint test fmt fmt-check tidy-check vet golangci-lint vuln fuzz hooks

## check: всё, что должно быть зелёным перед коммитом и в CI
check: lint vuln test

## lint: формат, go.mod, go vet и golangci-lint (сюда же подключится npm run lint)
lint: fmt-check tidy-check vet golangci-lint

## test: все тесты под race-детектором, в случайном порядке, без кэша
test:
	$(GO) test -race -shuffle=on -count=1 ./...

## fmt: отформатировать код
fmt:
	$(GOLANGCI_LINT) fmt

## fmt-check: gofumpt и goimports; пустой diff — всё отформатировано (иначе make fmt)
fmt-check:
	$(GOLANGCI_LINT) fmt --diff

tidy-check:
	$(GO) mod tidy -diff

vet:
	$(GO) vet ./...

## golangci-lint: все линтеры из .golangci.yml
golangci-lint:
	$(GOLANGCI_LINT) config verify
	$(GOLANGCI_LINT) run ./...

## vuln: известные уязвимости в вызываемом коде (база обновляется, нужен интернет)
vuln:
	$(GOVULNCHECK) ./...

## fuzz: короткий прогон fuzz-тестов (FUZZTIME=1m make fuzz — подольше)
FUZZTIME ?= 10s
fuzz:
	$(GO) test ./siq  -run '^$$' -fuzz '^FuzzParse$$' -fuzztime $(FUZZTIME)
	$(GO) test ./siq  -run '^$$' -fuzz '^FuzzRead$$'  -fuzztime $(FUZZTIME)
	$(GO) test ./game -run '^$$' -fuzz '^FuzzRoom$$'  -fuzztime $(FUZZTIME)

## hooks: включить pre-commit hook из .githooks (один раз после clone)
hooks:
	git config core.hooksPath .githooks
	@echo "pre-commit hook включён (.githooks/pre-commit)"
