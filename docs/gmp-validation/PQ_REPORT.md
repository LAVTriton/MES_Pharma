# Отчёт об эксплуатационной квалификации (PQ) — Этап 5

- **Система:** Платформа MES_Pharma (автономный стенд Docker Compose)
- **Дата выполнения:** 22 декабря 2026 г. (Europe/Moscow, UTC+3)
- **Окружение:** `HWSLAV` (Windows 11 Pro, Docker 29.10.2, PostgreSQL 16 Alpine, Go 1.27.5, React 19 / Nginx Unprivileged 1.27)
- **Набор автотестов:** `TestStage5_PerformanceQualification` (`services/mes-core/internal/httpapi/pq_stand_test.go`)
- **Итоговый статус:** **ПРОЙДЕНО (5/5 PQ-протоколов, 0 замечаний)**

## Состав развёрнутого стенда (`deploy/docker-compose.yml`)

| Контейнер | Базовый образ / сборка | Порт на хосте | Роль и изоляция | Состояние |
|---|---|---|---|---|
| `mes-pharma-postgres-1` | `postgres:16-alpine` | `127.0.0.1:5432` | Хранилище 19 таблиц (`000001`–`000005`), прикладная роль `mes_app` | `healthy` |
| `mes-pharma-device-simulators-1` | `distroless:nonroot` | внутренний (`:4001`, `:9143`, `:4101`) | Эмуляторы весов (Sartorius SBI 125.00 г), принтера ZPL, сканера | `healthy` |
| `mes-pharma-device-gateway-1` | `distroless:nonroot` | внутренний (`:8091`) | Шлюз оборудования; `MES_DATABASE_URL` отсутствует | `healthy` |
| `mes-pharma-integration-hub-1` | `distroless:nonroot` | внутренний (`:8092`) | Автономные симуляторы ERP / LIMS / «Честный ЗНАК» | `healthy` |
| `mes-pharma-mes-core-1` | `distroless:nonroot` | `127.0.0.1:8080` | Ядро MES, подключено к PostgreSQL строго под ролью `mes_app` | `healthy` |
| `mes-pharma-mes-ui-1` | `nginxinc/nginx-unprivileged:1.27-alpine` | `127.0.0.1:8088` | Статический интерфейс React и прокси `/api/`, `/healthz`, `/readyz` | `healthy` |

## Результаты выполнения протоколов PQ-01 — PQ-05

| Протокол | Область проверки | Фактический результат | Статус |
|---|---|---|---|
| **PQ-01** | Здоровье стенда, прокси UI, подключение PostgreSQL и изоляция Device Gateway | `GET /` -> HTTP 200 (`index.html`); `/healthz` и `/readyz` -> `db: "connected"`, `env: "dev"`; `docker inspect` подтвердил отсутствие `MES_DATABASE_URL` в `device-gateway` | **PASSED** (0.08 s) |
| **PQ-02** | Автономные интеграции ERP, LIMS и сериализации через `integration-hub` | Режим `LIVE` -> `http://integration-hub:8092`; получены заказы ERP (2), CoA из LIMS (`COA-2026-0001`, активность 98.50%), заказаны 5 кодов GS1 SGTIN; сохранены в `mes.integration_events` (3) и `mes.serialization_codes` (5) | **PASSED** (0.02 s) |
| **PQ-03** | Оборудование, Hard-Gated Line Clearance, MBR и FEFO-склад | Создана и утверждена QA рецептура MBR `v1.0`, выпущена партия сырья (`APPROVED`), создан HU, подтверждён подбор FEFO, выполнен Line Clearance на `SC-01` с двойной ЭП («четыре глаза») | **PASSED** (0.03 s) |
| **PQ-04** | Живое взвешивание (Device Gateway + Simulators), eBR, отклонение/CAPA, выпуск QA и досье GMP | Считан живой кадр весов `+125.00 g` (`net_mg=125000`, компенсация 122 500 мг @ 98.0%), напечатана ZPL-этикетка (`LBL-eb75953c`), зафиксировано и закрыто QA отклонение IPC OOS (`temp_c=28.5 C`) с CAPA, серия переведена в `RELEASED`, сформировано подписанное досье серии (JSON + HTML HTTP 200) | **PASSED** (0.04 s) |
| **PQ-05** | Перезапуск `mes-core`, гидратация состояния, целостность `audit_trail` и неизменяемость ALCOA+ | После `docker compose restart mes-core` сервис восстановился (`db: "connected"`), все сущности и досье серии сохранены; `GET /api/v1/audit/verify` подтвердил `valid=true` по всем **49** записям (`head=6e3047e39f19c0e5`); под ролью `mes_app` отклонены `DELETE`/`TRUNCATE` на всех 10 append-only таблицах и `UPDATE` на `mes.audit_trail` | **PASSED** (1.53 s) |

## Фактические счётчики строк PostgreSQL после PQ-05 (19 таблиц)

- `mes.audit_trail`: 49 | `mes.audit_anchor`: 0 | `mes.electronic_signatures`: 14
- `mes.rooms`: 1 | `mes.equipment`: 2 | `mes.equipment_elogbook`: 5 | `mes.line_clearances`: 1
- `mes.mbr_recipes`: 2 | `mes.material_lots`: 4 | `mes.handling_units`: 4 | `mes.inventory_movements`: 5
- `mes.batch_orders`: 2 | `mes.dispense_records`: 1 | `mes.ebr_step_records`: 2 | `mes.deviations`: 1 | `mes.batch_releases`: 1
- `mes.integration_events`: 3 | `mes.serialization_codes`: 5 | `mes.gmp_reports`: 1
