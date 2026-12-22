# Project MES v2.0 — расширяемая модульная платформа (архитектурная спецификация)

| Атрибут | Значение |
|---|---|
| Версия документа | 2.0.0-draft |
| Статус | На согласовании (реализация не начата) |
| Связанные решения | ADR-006, ADR-007, ADR-008, ADR-009 |
| Область валидации | GAMP 5, категория 4/5; EU GMP Annex 11; 21 CFR Part 11 |

## 1. Цели версии 2.0

1. Перевод платформы MVP на модульную архитектуру: прикладные модули взаимодействуют исключительно через общую платформу (`Platform Core`).
2. Единая точка входа — агрегатор модулей (Portal Shell) с выделенным входом в каждый модуль.
3. **Открытая расширяемость:** добавление 17-го и последующих модулей выполняется без изменения кода `Platform Core` — путём регистрации декларативного манифеста модуля (`ModuleManifest`) и развёртывания модуля.
4. Ролевая модель из 8 ролей с единичными правами (`resource.action`) и разделением обязанностей (SoD).
5. Версионность платформы и каждого модуля (SemVer) с фиксацией версий в `audit_trail` и отчётах GMP.

## 2. Архитектурная схема

```mermaid
flowchart TB
  U[Пользователи: OPERATOR, MASTER, TECHNOLOGIST, RECIPE_AUTHOR, RECIPE_APPROVER, QA, QP, ADMIN] --> SHELL
  subgraph CORE[Platform Core v2.x.y]
    SHELL[Агрегатор модулей / Portal Shell<br/>SSO OIDC, навигация по RBAC, индикация версий]
    REG[Реестр модулей и шлюз совместимости<br/>Fail-Closed]
    RBAC[RBAC: динамическая регистрация единичных прав]
    BUS[Platform Bus: версионированные команды и события]
    AUD[Audit Trail SHA-256 + ЭП 21 CFR Part 11]
    RUN[Run Types: TEST / ENGINEERING / GMP]
    SFB[Shopfloor Integration Bus<br/>MSI Plug and Produce + Message Broker / Processor]
  end
  SHELL --> REG
  REG --> RBAC
  REG --> BUS
  subgraph MODS[Прикладные модули — расширяемый набор]
    M1[mod-admin] --- M2[mod-objects] --- M3[mod-cleaning] --- M4[mod-elogbook]
    M5[mod-recipes] --- M6[mod-inventory] --- M7[mod-operator] --- M8[mod-ipc]
    M9[mod-quality] --- M10[mod-change-control] --- M11[mod-reports] --- M12[mod-integrations]
    M13[mod-ems] --- M14[mod-analytics] --- M15[mod-audit] --- M16[mod-serialization]
    MN[mod-N — будущие модули<br/>регистрация через ModuleManifest]
  end
  BUS <--> MODS
  MODS --> AUD
  SFB <--> DEV[Производственное оборудование, весы, принтеры, OPC UA]
  M12 <--> EXT[ERP / SAP EWM, LIMS, МДЛП «Честный ЗНАК»]
```

## 3. Принципы открытой расширяемости

| № | Принцип | Требование |
|---|---|---|
| P-1 | Изоляция данных | Каждый модуль владеет собственной схемой БД (`db_schema_prefix`). Прямое обращение к таблицам другого модуля запрещено; обмен — только через API и Platform Bus. |
| P-2 | Декларативная регистрация | Модуль описывает себя манифестом `ModuleManifest`; ядро не содержит перечня модулей в коде. |
| P-3 | Fail-Closed совместимость | Модуль с несовместимой версией платформы или контракта переводится в `INCOMPATIBLE` и не монтируется. |
| P-4 | Контрактное взаимодействие | События и команды Platform Bus версионированы (`<module_id>.<event>.v<N>`); удаление поля допускается только в новой мажорной версии контракта. |
| P-5 | Модульная валидация | Границы валидации GAMP 5 задаются полем `validation_scope`; изменение модуля требует ревалидации только его границы и затронутых контрактов. |

## 4. Контракт `ModuleManifest`

### 4.1. Пример манифеста

```json
{
  "module_id": "mod-cleaning",
  "display_name": "Управление очистками",
  "module_version": "2.0.0",
  "api_version": "v2",
  "requires_platform": ">=2.0.0 <3.0.0",
  "run_type": "GMP",
  "ui_entry": {
    "route": "/modules/mod-cleaning",
    "remote_entry": "/modules/mod-cleaning/remoteEntry.js",
    "icon": "cleaning",
    "menu_order": 30
  },
  "api_prefix": "/api/v2/modules/mod-cleaning",
  "declared_permissions": [
    { "code": "cleaning.config.write", "description": "Создание и изменение типов и правил очистки", "gmp_critical": true },
    { "code": "cleaning.config.approve", "description": "Утверждение типов и правил очистки", "gmp_critical": true, "four_eyes": true },
    { "code": "cleaning.execute", "description": "Выполнение очистки", "gmp_critical": true },
    { "code": "cleaning.verify", "description": "Верификация выполненной очистки", "gmp_critical": true, "four_eyes": true }
  ],
  "published_events": ["mod-cleaning.cleaning.completed.v1", "mod-cleaning.cleaning.required.v1"],
  "subscribed_events": ["mod-objects.state.changed.v1", "mod-objects.timer.expired.v1", "mod-inventory.order.changeover.v1"],
  "health_endpoints": { "liveness": "/healthz", "readiness": "/readyz" },
  "db_schema_prefix": "cln_",
  "validation_scope": { "gamp_category": 4, "boundary": "mod-cleaning", "urs_prefix": "URS-CLN" }
}
```

### 4.2. Схема полей

| Поле | Тип | Обязательность | Правило проверки ядром |
|---|---|---|---|
| `module_id` | string | да | `^mod-[a-z0-9-]{2,40}$`, уникален в реестре |
| `display_name` | string | да | Наименование на русском языке |
| `module_version` | SemVer | да | Строго SemVer 2.0.0 |
| `api_version` | string | да | Поддерживаемая ядром версия контракта (`v2`) |
| `requires_platform` | SemVer range | да | Текущая `platform_version` должна входить в диапазон |
| `run_type` | enum | да | `TEST` / `ENGINEERING` / `GMP` |
| `ui_entry` | object | да | Маршрут `/modules/<module_id>` и дескриптор микрофронтенда |
| `api_prefix` | string | да | Строго `/api/v2/modules/<module_id>` |
| `declared_permissions` | array | да | Коды `resource.action`; конфликт с правами другого модуля — отказ регистрации |
| `published_events` / `subscribed_events` | array | да | Формат `<module_id>.<entity>.<event>.v<N>`; публикация только от имени своего `module_id` |
| `health_endpoints` | object | да | Доступность проверяется до активации |
| `db_schema_prefix` | string | да | Уникален; права учётной записи модуля ограничены своей схемой |
| `validation_scope` | object | да | Категория GAMP 5, граница валидации, префикс URS |

### 4.3. Жизненный цикл регистрации модуля

1. Развёртывание контейнера модуля и подача манифеста в реестр (`POST /api/v2/platform/modules`, право `platform.module.register`, роль `ADMIN`).
2. Проверка ядром: схема манифеста, подпись образа, SemVer-совместимость, уникальность прав, событий и схемы БД, доступность `health_endpoints`.
3. Для модулей с `run_type = GMP` — утверждение активации ролью `QA` (`platform.module.approve`, принцип «четырёх глаз»).
4. Автоматические действия ядра: монтирование навигации в агрегаторе, регистрация единичных прав в `mod-admin`, подписка маршрутов Platform Bus, запись события в `audit_trail`.
5. Непрерывный контроль состояния: `ACTIVE`, `DEGRADED` (недоступна часть зависимостей), `MAINTENANCE` (плановые работы, запись запрещена), `INCOMPATIBLE` (блокировка Fail-Closed).

## 5. Агрегатор модулей (Portal Shell)

- Аутентификация SSO/OIDC (интеграция с AD), единая сессия для всех модулей.
- Отображение только тех модулей, для которых у пользователя есть хотя бы одно единичное право.
- Индикаторы версии платформы и версии каждого модуля, статус совместимости.
- Выделенная точка входа каждого модуля: `/modules/<module_id>`.

## 6. Версионность

- Версия платформы (`platform_version`) и версия каждого модуля (`module_version`) — по SemVer 2.0.0.
- API: `GET /api/v2/platform/version`, `GET /api/v2/platform/modules`.
- Каждая запись `audit_trail` и каждый сформированный отчёт GMP обязательно содержат `platform_version`, `module_id` и `module_version`.
- Объекты конфигурации (рецептуры, библиотечные элементы, типы и правила очистки, шаблоны отчётов и этикеток) имеют собственную версионность и неизменяемы после утверждения.

## 7. Режимы выпуска (Run Types)

| Режим | Назначение | Матрица утверждения |
|---|---|---|
| `TEST` | Разработка и отладка, данные не имеют статуса GMP | Автор |
| `ENGINEERING` | Инженерные и валидационные прогоны | Автор + `TECHNOLOGIST` |
| `GMP` | Промышленное производство | Автор + согласующий (`RECIPE_APPROVER` для рецептур) + `QA` |

Объект переходит строго последовательно `TEST` → `ENGINEERING` → `GMP`; серии в режиме `GMP` могут использовать только объекты в режиме `GMP`.

## 8. Shopfloor Integration Bus (принцип MSI Plug & Produce)

- Стандартизированный контракт сообщений с производственным оборудованием (команда, ответ, событие, телеметрия) с версией и `correlation_id`.
- `Message Broker / Processor` транслирует собственные протоколы оборудования без нативной поддержки контракта (Modbus, OPC UA, последовательные интерфейсы весов, ZPL/TSPL).
- Спецификация интерфейса публикуется в `mod-integrations` для поставщиков оборудования.

## 9. Каталог прикладных модулей (16)

| № | Модуль | Назначение | Префикс прав | Очередь |
|---|---|---|---|---|
| 1 | `mod-admin` | Настройки системы, коннекторы, пользователи, группы, назначение ролей и прав, реестр модулей и мониторинг совместимости | `admin.*`, `platform.*` | 1 |
| 2 | `mod-objects` | Единое управление объектами: 4 раздела (оборудование, помещения, принтеры этикеток, вспомогательное оборудование и инвентарь) | `equipment.*`, `room.*`, `printer.*`, `aux_equipment.*` | 2 |
| 3 | `mod-cleaning` | Типы очисток и условные правила очистки по объектам | `cleaning.*` | 2 |
| 4 | `mod-elogbook` | Универсальный электронный журнал | `elogbook.*` | 2 |
| 5 | `mod-recipes` | Рецептуры ISA-88: библиотечные элементы, GMBR + PVL → PMBR, ESP | `recipe.*`, `library.*` | 3 |
| 6 | `mod-inventory` | Материалы, склад, партии/HU, контейнеры, FEFO, генеалогия и производственные заказы | `inventory.*`, `orders.*` | 3 |
| 7 | `mod-operator` | Рабочее место оператора: запуск заказа, пошаговое исполнение рецепта | `operator.*` | 4 |
| 8 | `mod-ipc` | Контроль в процессе и отбор проб, заявки LIMS, баланс масс | `ipc.*` | 4 |
| 9 | `mod-quality` | Качество, отклонения, CAPA, RBE, выпуск серий (`QA`/`QP`) | `quality.*`, `batch.*` | 4 |
| 10 | `mod-change-control` | Управление изменениями (CR) с оценкой влияния | `change.*` | 3 |
| 11 | `mod-reports` | Конструкторы отчётов и этикеток, версионность, прослеживаемость, утверждение, подписанные отчёты | `report.*`, `label.*` | 3 |
| 12 | `mod-integrations` | Потоки интеграции, Outbox/Inbox/DLQ, переотправка, спецификация MSI | `integrations.*` | 1 |
| 13 | `mod-ems` | Мониторинг производственной среды (EU GMP Annex 1) | `ems.*` | 5 |
| 14 | `mod-analytics` | OEE, выход годного, CPV, Design Space, PQR/APR | `analytics.*` | 5 |
| 15 | `mod-audit` | Просмотр и криптографическая верификация Audit Trail, реестр ЭП, якорение в SIEM | `audit.*` | 1 |
| 16 | `mod-serialization` | Маркировка, сериализация и агрегация (GS1 SGTIN/SSCC, МДЛП) | `serialization.*` | 6 (финальная) |

Исключено из контура v2.0: `mod-training` (обучение и допуски персонала).

## 10. Ролевая модель (8 ролей) и матрица единичных прав

Обозначения: **W** — создание/изменение (`*.write`), **A** — утверждение (`*.approve`), **E** — исполнение, **R** — чтение, **—** — нет доступа.

| Модуль / ресурс | OPERATOR | MASTER | TECHNOLOGIST | RECIPE_AUTHOR | RECIPE_APPROVER | QA | QP | ADMIN |
|---|---|---|---|---|---|---|---|---|
| `admin.*`, `platform.module.register` | — | — | — | — | — | R | R | W |
| `platform.module.approve` (GMP) | — | — | — | — | — | A | — | — |
| `equipment.*`, `room.*`, `printer.*`, `aux_equipment.*` | R, E (сканирование статуса) | W | W | R | — | A | R | — |
| `cleaning.config.*` | — | R | W | — | — | A | R | — |
| `cleaning.execute` / `cleaning.verify` | E | E, A (verify) | R | — | — | A (verify) | R | — |
| `elogbook.*` | W (записи) | W | W | — | — | A (периодический обзор) | R | — |
| `recipe.*`, `library.*` | — | R | R | W | A | A | R | — |
| `inventory.*` | E | W, E | R | — | — | A (статусы ОКК) | R | — |
| `orders.*` | R (доступные заказы) | W, E | W | — | — | R | R | — |
| `operator.*` | E | E, A (вторая подпись) | R | — | — | R | R | — |
| `ipc.*` | E | E | W (планы отбора) | — | — | A | R | — |
| `quality.deviation.*`, `quality.capa.*` | W (регистрация) | W | W | — | — | A | R | — |
| `batch.review` / `batch.release` | — | — | — | — | — | A (review) | A (release) | — |
| `change.*` | — | W | W | W | A | A | R | — |
| `report.template.*`, `label.template.*` | — | R | W | W | — | A | R | — |
| `report.generate` | — | E | E | — | — | E | E | — |
| `integrations.read` / `flow.manage` / `message.replay` | — | — | R | — | — | R | — | W, E |
| `ems.*` | R | R | W (пределы) | — | — | A | R | — |
| `analytics.*` | — | R | R | R | R | R | R | — |
| `audit.*` | — | — | — | — | — | R | R | R |
| `serialization.*` | E | E | W | — | — | A | R | — |

Обязательные правила SoD:
1. Права `*.write` и `*.approve` — разные единичные права; одновременное наличие допускается, но действует проверка уровня исполнителя: `actor_guid` утверждающего ≠ `actor_guid` автора или последнего редактора версии.
2. `ADMIN` управляет настройками, пользователями, группами, коннекторами и реестром модулей и **никогда** не получает права утверждения GMP-объектов и выпуска серий (блокируется ядром при назначении).
3. `RECIPE_AUTHOR` создаёт MBR и библиотечные элементы; утверждают `RECIPE_APPROVER` и `QA`; окончательное решение о выпуске серии принимает только `QP`.
4. Новые модули регистрируют свои права через `declared_permissions`; назначение их ролям выполняется в `mod-admin` с фиксацией в `audit_trail`.

## 11. `mod-objects`: модель объектов

- **4 раздела:** производственное оборудование, производственные помещения, принтеры этикеток (протокол ZPL/TSPL, адрес TLS, DPI, формат носителя, привязка к рабочему месту), вспомогательное оборудование и инвентарь (контейнеры, бины, тара).
- **Иерархия «Класс → Тип → Экземпляр (EQ ID)»:** класс задаёт единый набор обязательных базовых параметров (код, наименование, местоположение, ответственный, статус, статус метрологии, режим выпуска); тип — специализированные настройки (типизированные атрибуты JSONB со схемой) и диаграмму состояний; экземпляр — индивидуальные значения.
- **Диаграмма состояний** с матрицей разрешённых переходов:

```mermaid
stateDiagram-v2
  [*] --> DRAFT
  DRAFT --> CLEAN: утверждение QA
  CLEAN --> IN_USE: сканирование штрихкода, проверки пройдены
  IN_USE --> DIRTY: завершение операции / счётчик
  CLEAN --> DIRTY: истечение CHT
  DIRTY --> IN_CLEANING: запуск очистки (mod-cleaning)
  IN_CLEANING --> CLEAN: верификация очистки
  DIRTY --> QUARANTINE: истечение DHT
  CLEAN --> IN_MAINTENANCE: ТО / калибровка просрочена
  IN_MAINTENANCE --> DIRTY: завершение работ
  QUARANTINE --> IN_CLEANING: решение QA
```

- **Таймеры** (CHT, DHT, срок поверки/калибровки) и **счётчики** (серии в кампании, циклы) с автоматической блокировкой.
- **Статус метрологии** (поверка, проверка, калибровка) управляется по времени или выделенным workflow-рецептом (ESP).
- **Обязательное сканирование штрихкода** объекта перед использованием.
- Все изменения — в неизменяемом `audit_trail`; цикл «Черновик → Утверждение» с раздельными правами.

## 12. `mod-cleaning` и `mod-elogbook`

- `CleaningType` — версионируемая и утверждаемая запись: описание, метод, реагенты и режимы, CHT/DHT, требования к верификации и ЭП.
- `CleaningRule` — условная матрица по объекту/типу объекта: триггеры смены продукта, счётчиков кампании, таймеров CHT/DHT, ремонта, переходов состояний → требуемый тип очистки. Fail-Closed блокировка объекта до верификации.
- `mod-elogbook` — настраиваемые шаблоны записей, автоматическое наполнение событиями Platform Bus (исполнение, очистка, переходы состояний, калибровки), поиск и фильтры для инспекций, очередь периодического обзора QA.

## 13. `mod-recipes`, `mod-reports`, `mod-integrations`

- **Библиотечные элементы (Building Blocks)** валидируются однократно и включаются в рецептуры по ссылке; выпуск новой версии элемента запускает анализ влияния и автоматическое создание CR в `mod-change-control`.
- **GMBR + PVL → PMBR:** генерическая рецептура параметризуется списком значений продукта.
- **ESP:** спецификации оборудования для workflow калибровки, проверки и очистки.
- **`mod-reports`:** конструктор этикеток (ZPL/визуальный) и отчётов (досье eBR, генеалогия, протоколы, экспорт Word/PowerPoint); каждый шаблон имеет SemVer-версию, прослеживаемость «серия/этикетка → версия шаблона» и раздельные права создания и утверждения; формирование подписанных отчётов.
- **`mod-integrations`:** потоки ERP/LIMS/МДЛП, статусы сообщений `QUEUED` → `IN_FLIGHT` → `DELIVERED` / `FAILED` / `STUCK` / `DEAD_LETTER`, трассировка по `correlation_id`, идемпотентная переотправка (Replay/Redrive) с обязательной причиной и записью в `audit_trail`.

## 14. Поэтапная дорожная карта реализации

| Очередь | Состав | Критерий завершения |
|---|---|---|
| 1. Ядро платформы | `Platform Core` (реестр, `ModuleManifest`, агрегатор, Platform Bus, версионность, Run Types, RBAC 8 ролей), `mod-admin`, `mod-audit`, `mod-integrations` (перенос integration-hub) | Регистрация тестового модуля без изменения ядра; OQ совместимости Fail-Closed |
| 2. Объекты и очистки | `mod-objects` (4 раздела), `mod-cleaning`, `mod-elogbook` | Блокировка объектов по таймерам/счётчикам, автоматический eLogbook |
| 3. Рецептуры и конфигурация | `mod-recipes` (LE, GMBR/PVL/PMBR, ESP), `mod-change-control`, `mod-reports`, `mod-inventory` (+ `orders.*`) | Анализ влияния → CR; утверждённые шаблоны с прослеживаемостью |
| 4. Исполнение и качество | `mod-operator`, `mod-ipc`, `mod-quality` | Сквозная серия eBR с RBE и выпуском QP |
| 5. Среда и аналитика | `mod-ems`, `mod-analytics` | Привязка экскурсий EMS к сериям; CPV/PQR |
| 6. Финальная очередь | `mod-serialization` | Эмиссия, агрегация, reconciliation с МДЛП |

Модули MVP (`mes-core`, `device-gateway`, `integration-hub`) поэтапно декомпозируются в модули v2.0 с сохранением валидированного статуса через регрессионные OQ/PQ.
