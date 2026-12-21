# Интеграционные тесты

Каталог предназначен для API- и контрактных тестов с PostgreSQL (DEV-стенд `deploy/docker-compose.dev.yml`).

Планируемые проверки:

- Применение миграции `000001_init_audit_and_core.sql` и запрет `UPDATE`/`DELETE`/`TRUNCATE` в `mes.audit_trail` (OQ-01).
- Проверка целостности хеш-цепочки Audit Trail (OQ-02).
- Контракт gRPC over mTLS между MES Core и шлюзами.

Тесты маркируются идентификаторами требований URS/FS для матрицы трассируемости.
