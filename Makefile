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

# Минимальное покрытие тестами, %: уровень на момент SAN-10, поэтому снижение роняет
# `make test`. У game запас в полпроцента: в её тестах есть случайные игры.
# Покрытие выросло — подними порог; ниже 80 для game, siq и entity нельзя.
COVERAGE_MIN := total=89.50 svoyak/internal/usecase/game=94.40 svoyak/internal/siq=90.00 svoyak/internal/entity=90.00

# Системы, под которые проект обязан собираться.
BUILD_OS := linux darwin windows

.PHONY: check lint go-lint build test fmt fmt-check tidy-check vet golangci-lint web-lint web-test contract vuln fuzz hooks funnel-server pr-size

## funnel-server: сервер для игры через Tailscale Funnel; доступ из интернета не открывает (PORT=9000 — другой порт, KEY_FILE=файл — свой ключ хозяина)
PORT ?= 8080
funnel-server:
	@GO="$(GO)" KEY_FILE="$(KEY_FILE)" ./scripts/funnel-server.sh "$(PORT)"

## check: всё, что должно быть зелёным перед коммитом и в CI
check: lint vuln build test web-test

## lint: формат, go.mod, go vet, golangci-lint и проверки веб-клиента
lint: go-lint web-lint

## go-lint: формат, go.mod, go vet и golangci-lint
go-lint: fmt-check tidy-check vet golangci-lint

## build: сборка всех пакетов под linux, darwin и windows
build:
	set -e; for os in $(BUILD_OS); do echo "GOOS=$$os go build ./..."; GOOS=$$os $(GO) build ./...; done

## test: все тесты под race-детектором, в случайном порядке, без кэша, и порог покрытия
test:
	$(GO) test -race -shuffle=on -count=1 -coverprofile=coverage.out ./...
	./scripts/coverage.sh coverage.out $(COVERAGE_MIN)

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

## web-test: тесты веб-клиента (node --test, без зависимостей)
web-test:
	$(NPM) test

## contract: обновить типы протокола для клиента (web/types) по структурам Go
contract:
	UPDATE_CONTRACT=1 $(GO) test ./internal/httpapi -run '^TestWebContract$$' -count=1

## vuln: известные уязвимости в вызываемом коде (база обновляется, нужен интернет)
vuln:
	$(GOVULNCHECK) ./...

## fuzz: короткий прогон fuzz-тестов (FUZZTIME=1m make fuzz — подольше)
FUZZTIME ?= 10s
fuzz:
	$(GO) test ./internal/siq -run '^$$' -fuzz '^FuzzParse$$' -fuzztime $(FUZZTIME)
	$(GO) test ./internal/siq -run '^$$' -fuzz '^FuzzRead$$' -fuzztime $(FUZZTIME)
	$(GO) test ./internal/usecase/game -run '^$$' -fuzz '^FuzzRoom$$' -fuzztime $(FUZZTIME)

## pr-size: не слишком ли большой PR: коммиты ветки против origin/main (сначала git fetch origin); предел в scripts/pr-size.sh
# В check не входит: нужен свежий origin/main, а его без сети не получить.
pr-size:
	@./scripts/pr-size.sh

## hooks: включить pre-commit hook из .githooks (один раз после clone)
hooks:
	git config core.hooksPath .githooks
	@echo "pre-commit hook включён (.githooks/pre-commit)"
