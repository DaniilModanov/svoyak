# Проверки проекта. `make check` — то, что нужно прогнать перед коммитом;
# CI должен вызывать эти же цели, чтобы локально и в CI было одно и то же.

GO ?= go

.PHONY: check lint test fmt fmt-check tidy-check vet fuzz hooks

## check: всё, что должно быть зелёным перед коммитом и в CI
check: lint test

## lint: формат, go.mod и go vet (сюда же подключатся golangci-lint и npm run lint)
lint: fmt-check tidy-check vet

## test: все тесты под race-детектором, в случайном порядке, без кэша
test:
	$(GO) test -race -shuffle=on -count=1 ./...

## fmt: отформатировать код
fmt:
	gofmt -w .

fmt-check:
	@files="$$(gofmt -l .)"; if [ -n "$$files" ]; then \
		echo "gofmt: не отформатированы (make fmt):"; echo "$$files"; exit 1; fi

tidy-check:
	$(GO) mod tidy -diff

vet:
	$(GO) vet ./...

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
