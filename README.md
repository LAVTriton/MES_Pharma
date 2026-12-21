# MES_Pharma

Защищённая отказоустойчивая on-premise Enterprise MES-платформа для фармацевтического производства твёрдых и жидких лекарственных форм. Платформа проектируется и разрабатывается в соответствии с требованиями GMP РФ и ЕАЭС, FDA 21 CFR Part 11, GAMP 5 и принципами целостности данных ALCOA+.

> Текущий этап: **Этап 0 — инициализация монорепозитория, архитектура v2.0 и DevSecOps-каркас.** Прикладная бизнес-логика будет реализована на последующих этапах.

## Ключевые характеристики

- Полностью автономная эксплуатация on-premise без облачных зависимостей (Air-Gapped Supply Chain).
- Целевая платформа: Astra Linux Special Edition (ЗПС, мандатный контроль целостности), СУБД PostgreSQL 16+ / Postgres Pro.
- Доменная аутентификация: внутренний OIDC IdP + Windows Active Directory (Kerberos/SPNEGO, LDAPS 636/TCP с CA Pinning).
- Неизменяемый Audit Trail (append-only, хеш-цепочка SHA-256, подпись Vault Transit, внешнее якорение в SIEM/WORM).
- Электронные подписи по 21 CFR Part 11 с повторной аутентификацией и правилом «четыре глаза».
- Crypto Provider Interface с заделом под ГОСТ Р 34.10-2012 / 34.11-2012.

## Модули первой очереди (MVP)

| № | Модуль | Назначение |
|---|---|---|
| 1 | Оборудование и помещения | Иерархия ISA-95, статусы чистоты, таймеры CHT/DHT, Hard-Gated Line Clearance, eLogbook, поверки |
| 2 | Управление рецептурами (MBR) | Жизненный цикл ISA-88, модульные блоки, Potency Compensation |
| 3 | Движение сырья и статусы качества | Партии и тарные места (HU), статусы качества, FEFO, прослеживаемость |
| 4 | Взвешивание и дозирование (Weigh & Dispense) | Первая стадия eBR, сканирование GS1, приём стабильного веса, двойная подпись, Fail-Closed |
| 5 | Печать этикеток на тарные места | Шаблоны DataMatrix / Code128, печать ZPL/TSPL over TLS (9143/TCP) |
| 6 | Промежуточный отчёт по стадии (RBE) | Отчёт Review by Exception в PDF/A |
| 7 | Эмуляторы оборудования (DEV/TEST) | Весы Sartorius/Radwag, сканер ШК, виртуальный принтер; запрещены в PROD |

## Среды

| Среда | Назначение | Ключевые ограничения |
|---|---|---|
| DEV | Разработка и модульное тестирование | Эмуляторы оборудования, тестовый каталог OpenLDAP, запрет производственных данных |
| TEST | QA, интеграционное тестирование, DAST, валидация IQ/OQ/PQ | Только подписанные образы (Cosign) из внутреннего реестра |
| PROD | Промышленная эксплуатация 24/7 | HAProxy + Keepalived, Active-Active, PostgreSQL x3 (Patroni, ANY 1), Vault; эмуляторы исключены |

## Структура репозитория

```text
MES_Pharma/
├── .github/workflows/       # DevSecOps-пайплайн
├── .vscode/                 # Конфигурация рабочего пространства VS Code
├── docs/
│   ├── architecture/        # Архитектура v2.0 и решения ADR
│   └── gmp-validation/      # Шаблоны GAMP 5: URS, FS, IQ/OQ, матрица трассируемости
├── services/
│   ├── mes-core/            # Ядро MES (Go)
│   ├── device-gateway/      # Шлюз производственного оборудования (Go)
│   ├── device-simulators/   # Эмуляторы весов, сканера и принтера (только DEV/TEST)
│   └── integration-hub/     # Изолированный шлюз интеграций SAP ERP/EWM, PharmTrace
├── web/mes-ui/              # Клиентское приложение (React + TypeScript + Vite)
├── deploy/                  # Docker Compose DEV, конфигурации сред, Astra Linux
└── tests/                   # Интеграционные и сквозные тесты
```

## Запуск DEV-стенда

Требования к рабочему месту: Git, Go 1.23+, Node.js 20+ (LTS), Docker (Docker Desktop / Docker Engine), VS Code.

```bash
cp deploy/.env.dev.example deploy/.env.dev   # заполнить локальные значения (не коммитить)
make dev-up                                  # PostgreSQL 16, OpenLDAP, эмуляторы оборудования
make test                                    # модульные тесты Go-сервисов
make ui-install && make ui-dev               # клиентское приложение на http://localhost:5173
make run-core                                # MES Core на http://localhost:8080 (/healthz, /readyz)
```

## Правила разработки

- Секреты, пароли, ключи и сертификаты в репозитории запрещены: используются только шаблоны `*.example` с плейсхолдерами. Контроль выполняется gitleaks на рабочем месте и в CI.
- Каждое изменение проходит через Pull Request с код-ревью и блокирующими проверками безопасности (SAST, SCA, SBOM).
- Изменения, влияющие на GMP-функции, сопровождаются обновлением матрицы трассируемости (`docs/gmp-validation/TRACEABILITY_MATRIX.md`).
- Архитектурные решения фиксируются в виде ADR в `docs/architecture/`.

## Документация

- [Архитектура v2.0](docs/architecture/ARCHITECTURE.md)
- [ADR-001 Технологический стек](docs/architecture/ADR-001-tech-stack-astra-go-pg.md)
- [ADR-002 GMP, ALCOA+ и Audit Trail](docs/architecture/ADR-002-gmp-alcoa-audit-trail.md)
- [ADR-003 Отказоустойчивая топология PROD](docs/architecture/ADR-003-ha-prod-topology-pg-quorum.md)
- [ADR-004 Шлюз оборудования и эмуляторы](docs/architecture/ADR-004-device-gateway-and-simulators.md)
- [ADR-005 DevSecOps, Air-Gapped и Validation-as-Code](docs/architecture/ADR-005-devsecops-airgapped-validation.md)
- [Шаблоны валидации GAMP 5](docs/gmp-validation/)
