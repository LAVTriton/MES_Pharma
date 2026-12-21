# MES_Pharma — цели сборки, проверки и запуска DEV-стенда
SERVICES := mes-core device-gateway device-simulators integration-hub
COMPOSE  := docker compose -f deploy/docker-compose.dev.yml --env-file deploy/.env.dev

.PHONY: help build test vet lint sec ui-install ui-dev ui-build dev-up dev-down run-core run-sim sbom

help: ## Перечень целей
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

build: ## Сборка всех Go-сервисов
	@for s in $(SERVICES); do (cd services/$$s && go build -trimpath -o ../../bin/$$s ./cmd/...) || exit 1; done

test: ## Модульные тесты Go-сервисов
	@for s in $(SERVICES); do (cd services/$$s && go test -race -count=1 ./...) || exit 1; done

vet: ## Статический анализ go vet
	@for s in $(SERVICES); do (cd services/$$s && go vet ./...) || exit 1; done

lint: vet ## Линтинг Go и фронтенда
	cd web/mes-ui && npm run lint

sec: ## Локальные проверки безопасности (gitleaks, gosec, govulncheck)
	gitleaks detect --config .gitleaks.toml --redact
	@for s in $(SERVICES); do (cd services/$$s && gosec ./... && govulncheck ./...) || exit 1; done

ui-install: ## Установка зависимостей клиентского приложения
	cd web/mes-ui && npm ci || npm install

ui-dev: ## Запуск клиентского приложения в режиме разработки
	cd web/mes-ui && npm run dev

ui-build: ## Сборка клиентского приложения
	cd web/mes-ui && npm run build

dev-up: ## Запуск DEV-стенда (PostgreSQL, OpenLDAP, эмуляторы)
	$(COMPOSE) up -d --build

dev-down: ## Остановка DEV-стенда
	$(COMPOSE) down

run-core: ## Запуск MES Core локально
	cd services/mes-core && MES_ENV=dev go run ./cmd/mes-core

run-sim: ## Запуск эмуляторов оборудования локально
	cd services/device-simulators && MES_ENV=dev go run ./cmd/simulators

sbom: ## Формирование SBOM (CycloneDX)
	trivy fs --format cyclonedx --output sbom.cdx.json .
