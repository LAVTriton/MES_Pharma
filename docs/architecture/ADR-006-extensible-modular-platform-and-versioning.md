# ADR-006: Расширяемая модульная платформа и версионность

- **Статус:** Предложено (на согласовании)
- **Дата:** 2026-12-22
- **Версия платформы:** 2.0.0
- **Связанный документ:** [PLATFORM_V2_MODULAR_ARCHITECTURE.md](PLATFORM_V2_MODULAR_ARCHITECTURE.md)

## Контекст
Платформа MVP реализована как набор сервисов (`mes-core`, `device-gateway`, `integration-hub`) с фиксированным составом функций. Требуется модульная платформа с единой точкой входа, в которой состав модулей может расширяться без изменения ядра, а версия платформы и каждого модуля прослеживается в данных GMP.

## Решение
1. Ввести `Platform Core` со сквозными сервисами: агрегатор модулей (Portal Shell, SSO/OIDC), реестр модулей, RBAC, Platform Bus, Audit Trail и ЭП, Run Types, Shopfloor Integration Bus.
2. Каждый модуль описывается декларативным контрактом `ModuleManifest` (`module_id`, `display_name`, `module_version`, `api_version`, `requires_platform`, `ui_entry`, `api_prefix`, `declared_permissions`, `published_events`, `subscribed_events`, `health_endpoints`, `db_schema_prefix`, `validation_scope`). Ядро не содержит перечня модулей в коде.
3. Шлюз совместимости работает по принципу Fail-Closed и присваивает модулю состояние `ACTIVE` / `DEGRADED` / `MAINTENANCE` / `INCOMPATIBLE`.
4. Добавление модуля (17-го и последующих) = регистрация манифеста + развёртывание; ядро автоматически монтирует навигацию `/modules/<module_id>`, регистрирует единичные права, маршрутизирует события. Активация GMP-модуля утверждается `QA`.
5. Изоляция данных: собственная схема БД модуля, межмодульный обмен только через API `/api/v2/modules/<module_id>` и версионированные события Platform Bus.
6. Версионность SemVer 2.0.0 для платформы и модулей; API `/api/v2/platform/version` и `/api/v2/platform/modules`; обязательная фиксация `platform_version`, `module_id`, `module_version` в каждой записи `audit_trail` и в каждом отчёте GMP.
7. Режимы выпуска `TEST` → `ENGINEERING` → `GMP` с собственными матрицами утверждения для рецептур, шаблонов, правил и модулей.
8. Shopfloor Integration Bus по принципу MSI Plug & Produce: единый контракт сообщений и `Message Broker / Processor` для оборудования без нативной поддержки.

## Последствия
- Положительные: расширяемость без ревалидации ядра, модульная валидация GAMP 5 по `validation_scope`, полная прослеживаемость версий.
- Отрицательные: необходимость контрактного тестирования событий и сопровождения матрицы совместимости.
- Требования: URS-MOD-*, URS-VER-*.
