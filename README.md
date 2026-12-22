# MES_Pharma

Защищённая отказоустойчивая on-premise Enterprise MES-платформа для фармацевтического производства твёрдых и жидких лекарственных форм. Платформа проектируется и разрабатывается в соответствии с требованиями GMP РФ и ЕАЭС, FDA 21 CFR Part 11, GAMP 5 и принципами целостности данных ALCOA+.

> Текущий этап: **Этап 3 — взвешивание и дозирование (Weigh & Dispense), исполнение электронного маршрутного листа (eBR Execution), отклонения/RBE и интеграция с `device-gateway`** (SQL-миграция `000004`, драйверы MT-SICS/SBI и ZPL в `device-gateway`, модули `weighdispense` и `ebr`, маршруты HTTP API, разделы `WeighDispensePanel` и `EBRPanel` в `web/mes-ui`, автотесты GAMP 5 `OQ-01`–`OQ-20`).

## Ключевые характеристики

- Полностью автономная эксплуатация on-premise без облачных зависимостей (Air-Gapped Supply Chain).
- Целевая платформа: Astra Linux Special Edition (ЗПС, мандатный контроль целостности), СУБД PostgreSQL 16+ / Postgres Pro.
- Доменная аутентификация: внутренний OIDC IdP + Windows Active Directory (Kerberos/SPNEGO, LDAPS 636/TCP с CA Pinning), матрица RBAC с разделением обязанностей.
- Неизменяемый Audit Trail (append-only, хеш-цепочка SHA-256, криптоподпись Ed25519 / HashiCorp Vault Transit по TLS 1.3, внешнее якорение RFC 5424 SIEM/WORM).
- Электронные подписи по 21 CFR Part 11 с обязательной повторной аутентификацией и жёстким правилом «четыре глаза» (аудит всех успешных и отклонённых попыток).
- Crypto Provider Interface с заделом под ГОСТ Р 34.10-2012 / 34.11-2012.

## Реализованные API Этапа 1 (`mes-core`)

| Метод и маршрут | Доступ | Назначение |
|---|---|---|
| `GET /healthz`, `GET /readyz` | Публичный | Проверка готовности ядра и активного криптопровайдера |
| `GET /api/v1/auth/dev-accounts`, `POST /api/v1/auth/dev-token` | Только `DEV`/`TEST` (отключено в `PROD`) | Список тестовых учётных записей и выпуск локального JWT |
| `GET /api/v1/auth/me` | Аутентифицированный | Текущий субъект, роли и эффективные разрешения RBAC |
| `GET /api/v1/audit` | `audit:read` | Просмотр неизменяемого журнала аудита с фильтрацией |
| `GET /api/v1/audit/verify` | `audit:verify` | Полная верификация последовательности, SHA-256 и подписей цепочки |
| `POST /api/v1/esign/sign` | `esign:sign` | Первичная электронная подпись 21 CFR Part 11 |
| `POST /api/v1/esign/cosign` | `esign:cosign` | Второе подписание («четыре глаза», роли `supervisor`/`qa`) |
| `GET /api/v1/esign` | `esign:read` | Просмотр зарегистрированных электронных подписей |

## Реализованные API Этапа 2 (`mes-core`)

| Метод и маршрут | Доступ | Назначение |
|---|---|---|
| `GET/POST /api/v1/equipment/rooms`, `GET/POST /api/v1/equipment` | `equipment:read` / `equipment:manage` | Реестр помещений и производственного оборудования (ISA-95) |
| `POST /api/v1/equipment/{id}/status` | `equipment:manage` | Смена статуса чистоты, CHT/DHT и сроков поверки с записью в eLogbook |
| `POST /api/v1/equipment/{id}/line-clearance` | `equipment:clearance` | Hard-Gated Line Clearance с чек-листом и двойной электронной подписью |
| `POST /api/v1/equipment/{id}/calibration-oot` | `equipment:calibrate` | Регистрация Calibration OOT (перевод в `OUT_OF_SERVICE` и расчёт impact window) |
| `GET /api/v1/equipment/{id}/readiness`, `GET /api/v1/equipment/{id}/elogbook` | `equipment:read` | Проверка допуска к серии (Fail-Closed) и просмотр неизменяемого eLogbook |
| `GET/POST /api/v1/recipes`, `POST /api/v1/recipes/{id}/submit`, `POST /api/v1/recipes/{id}/approve` | `recipe:read` / `recipe:manage` / `recipe:approve` (QA) | Жизненный цикл ISA-88 MBR и утверждение с электронной подписью 21 CFR Part 11 |
| `POST /api/v1/recipes/{id}/potency-calc` | `recipe:read` | Расчёт компенсации активности АФС (Potency Compensation) в целых миллиграммах |
| `GET/POST /api/v1/inventory/lots`, `POST /api/v1/inventory/lots/{id}/quality-status` | `inventory:read` / `inventory:operate` / `inventory:quality` (QA) | Партии сырья, CoA и перевод статуса качества ролью QA |
| `GET/POST /api/v1/inventory/hus`, `POST /api/v1/inventory/fefo-allocate` | `inventory:read` / `inventory:operate` | Тарные места (HU / GS1 SSCC) и автоматический подбор по FEFO |
| `GET/POST /api/v1/inventory/movements`, `GET /api/v1/inventory/genealogy` | `inventory:read` / `inventory:operate` | Неизменяемый журнал движений сырья и полная прослеживаемость (Genealogy) |

## Реализованные API Этапа 3 (`mes-core` и `device-gateway`)

| Метод и маршрут | Доступ | Назначение |
|---|---|---|
| `POST /api/v1/weigh-dispense/dispense`, `GET /api/v1/weigh-dispense/records` | `weighdispense:execute` / `batch:read` | Fail-Closed взвешивание по MT-SICS/SBI, Potency Compensation, FEFO, правило «четырёх глаз», списание в Genealogy и печать ZPL |
| `GET/POST /api/v1/ebr/batches` | `batch:read` / `batch:execute` | Создание производственной серии строго из утверждённой MBR (`APPROVED`) и просмотр реестра серий |
| `POST /api/v1/ebr/batches/{id}/start` | `batch:execute` | Запуск серии с Fail-Closed проверкой готовности оборудования (CHT/DHT/поверка) и Hard-Gated Line Clearance |
| `POST /api/v1/ebr/batches/{id}/steps` | `batch:execute` | Последовательное выполнение шагов eBR, контроль параметров IPC и авторегистрация отклонений при OOS/OOT |
| `GET /api/v1/ebr/batches/{id}/rbe` | `batch:read` | Сводка Review by Exception (RBE) по шагам, навескам, подписям и отклонениям |
| `POST /api/v1/ebr/batches/{id}/release` | `batch:release` (QA) | Выпуск или браковка серии исключительно ролью QA с ЭП `RELEASED_BY` и блокировкой при открытых `MAJOR`/`CRITICAL` отклонениях |
| `GET /api/v1/deviations`, `POST /api/v1/deviations/{id}/resolve` | `deviation:read` / `deviation:resolve` (QA) | Реестр производственных отклонений и закрытие с CAPA-обоснованием и ЭП 21 CFR Part 11 |
| `POST /api/v1/scales/read`, `POST /api/v1/printers/print` (`device-gateway`) | Внутренний шлюз | Чтение стабильной массы с весов Sartorius SBI / Radwag MT-SICS и защищённая печать этикеток ZPL |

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
| PROD | Промышленная эксплуатация 24/7 | HAProxy + Keepalived, Active-Active, PostgreSQL x3 (Patroni, ANY 1), Vault; эмуляторы и DEV-провайдер исключены |

## Структура репозитория

```text
MES_Pharma/
├── .github/workflows/       # DevSecOps-пайплайн
├── .vscode/                 # Конфигурация рабочего пространства VS Code
├── docs/
│   ├── architecture/        # Архитектура v2.0 и решения ADR
│   └── gmp-validation/      # Шаблоны GAMP 5: URS, FS, IQ/OQ, матрица трассируемости
├── services/
│   ├── mes-core/            # Ядро MES (Go 1.27.5): crypto, audit, auth, esign, httpapi
│   ├── device-gateway/      # Шлюз производственного оборудования (Go 1.27.5)
│   ├── device-simulators/   # Эмуляторы весов, сканера и принтера (только DEV/TEST)
│   └── integration-hub/     # Изолированный шлюз интеграций SAP ERP/EWM, PharmTrace
├── web/mes-ui/              # Клиентское приложение (React + TypeScript + Vite)
├── deploy/                  # Docker Compose DEV, конфигурации сред, Astra Linux
└── tests/                   # Интеграционные и сквозные тесты
```

## Запуск DEV-стенда

Требования к рабочему месту: Git, Go 1.27.5, Node.js 20+ (LTS), Docker (Docker Desktop / Docker Engine), VS Code.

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

## Интеграционный контур (Этап 4): автономные симуляторы и подключение промышленных систем

В `services/integration-hub` и `services/mes-core/internal/integrations` реализованы подключаемые адаптеры для ERP / SAP EWM, LIMS и системы сериализации «Честный ЗНАК» / МДЛП (GS1), а также автономные симуляторы этих систем для стендов `dev` и `test`. В среде `PROD` (`MES_ENV=prod`) симуляторы программно заблокированы, а отсутствие промышленных адресов переводит коннекторы в режим **Fail-Closed**.

### Переключение с автономных симуляторов на промышленные системы

| Переменная окружения | Назначение | Режим автономного стенда (`dev`/`test`) | Промышленная эксплуатация (`prod`) |
|---|---|---|---|
| `MES_ENV` | Контур эксплуатации | `dev` или `test` | `prod` |
| `MES_INTEGRATION_MODE` | Режим интеграций | `SIMULATOR` (по умолчанию в `dev`, если URL не заданы) | `LIVE` (`SIMULATOR` программно запрещён) |
| `MES_INTEGRATION_HUB_URL` | Адрес `integration-hub` для `mes-core` | не задан (встроенные симуляторы) или `http://127.0.0.1:8092` | `https://integration-hub.mes.internal:8444` |
| `MES_ERP_BASE_URL` / `MES_ERP_AUTH_HEADER_VALUE` | Промышленный шлюз ERP / SAP EWM | не задан | URL и учётные данные из защищённого хранилища |
| `MES_LIMS_BASE_URL` / `MES_LIMS_AUTH_HEADER_VALUE` | Промышленный шлюз LIMS | не задан | URL и учётные данные из защищённого хранилища |
| `MES_SERIALIZATION_BASE_URL` / `MES_SERIALIZATION_API_KEY` | Промышленный шлюз «Честный ЗНАК» / МДЛП | не задан | URL и ключ API из защищённого хранилища |

## Автономный стенд Docker Compose и квалификация PQ (Этап 5)

Полный 6-контейнерный стенд (`postgres:16-alpine`, `device-simulators`, `device-gateway`, `integration-hub`, `mes-core`, `mes-ui`) описан в `deploy/docker-compose.yml`.

```bash
cp deploy/.env.example deploy/.env
# Задайте локальные пароли и постоянный ключ Ed25519 (MES_CRYPTO_ED25519_KEY_B64) в deploy/.env
cd deploy && docker compose up -d --build
```

- Веб-интерфейс MES UI (с проксированием `/api/` и `/healthz`): `http://localhost:8088`
- Прямой HTTP API ядра `mes-core`: `http://localhost:8080`
- Эксплуатационная квалификация (`PQ-01`–`PQ-05`): `MES_PQ_BASE_URL=http://127.0.0.1:8088 MES_PQ_DB_URL=... go test -v -run TestStage5_PerformanceQualification ./internal/httpapi` (см. `docs/gmp-validation/PQ_REPORT.md`).


## Project MES v2.0: расширяемая модульная платформа (проектирование)

Версия 2.0 находится на стадии согласования архитектуры; прикладной код не изменён.

- Архитектурная спецификация: [docs/architecture/PLATFORM_V2_MODULAR_ARCHITECTURE.md](docs/architecture/PLATFORM_V2_MODULAR_ARCHITECTURE.md) — `Platform Core`, контракт `ModuleManifest`, агрегатор модулей, 16 прикладных модулей, ролевая модель из 8 ролей, дорожная карта.
- [ADR-006](docs/architecture/ADR-006-extensible-modular-platform-and-versioning.md) — расширяемая модульная платформа, версионность, Run Types.
- [ADR-007](docs/architecture/ADR-007-eight-role-rbac-and-sod.md) — ролевая модель из 8 ролей и разделение обязанностей.
- [ADR-008](docs/architecture/ADR-008-unified-objects-and-cleaning-engine.md) — единый модуль объектов, очистки, eLogbook.
- [ADR-009](docs/architecture/ADR-009-modular-recipes-reports-and-integration-flows.md) — рецептуры, отчёты и потоки интеграции.
- Требования v2.0 внесены в [матрицу трассируемости](docs/gmp-validation/TRACEABILITY_MATRIX.md).
