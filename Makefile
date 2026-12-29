# Проверки проекта. `make check` — то, что нужно прогнать перед коммитом;
# CI должен вызывать эти же цели, чтобы локально и в CI было одно и то же.

GO ?= go
NPM ?= npm

# Инструменты закреплены по версии и запускаются через `go run`: ставить их
# отдельно не нужно, в go.mod они не попадают, локально и в CI версия одна.
GOLANGCI_LINT_VERSION := v2.16.0
GOVULNCHECK_VERSION := v1.11.0
GOLANGCI_LINT := $(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GOVULNCHECK := $(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

.PHONY: check lint test fmt fmt-check tidy-check vet golangci-lint web-lint contract vuln fuzz hooks

## check: всё, что должно быть зелёным перед коммитом и в CI
check: lint vuln test

## lint: формат, go.mod, go vet, golangci-lint и проверки веб-клиента
lint: fmt-check tidy-check vet golangci-lint web-lint

## test: все тесты под race-детектором, в случайном порядке, без кэша
test:
	$(GO) test -race -shuffle=on -count=1 ./...

## fmt: отформатировать код
fmt: node_modules/.package-lock.json
	$(GOLANGCI_LINT) fmt
	$(NPM) run format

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

# Инструменты веб-клиента: версии заданы в package.json и package-lock.json.
# Скрипты установки пакетов отключены: линтерам они не нужны.
node_modules/.package-lock.json: package.json package-lock.json
	$(NPM) ci --ignore-scripts --no-audit --no-fund
	@touch $@

## web-lint: tsc, ESLint, Stylelint, html-validate и Prettier (нужен Node.js, версия в .nvmrc)
web-lint: node_modules/.package-lock.json
	$(NPM) run lint

## contract: обновить типы протокола для клиента (web/types) по структурам Go
contract:
	UPDATE_CONTRACT=1 $(GO) test ./server -run '^TestWebContract$$' -count=1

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
