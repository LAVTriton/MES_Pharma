-- Миграция 000005: таблицы интеграционного контура (ERP / LIMS / Сериализация) и архива регламентных отчётов GMP.
-- Соответствует требованиям 21 CFR Part 11, EU GMP Annex 11, ALCOA+ и GS1 / МДЛП «Честный ЗНАК».

BEGIN;

CREATE TABLE IF NOT EXISTS mes.integration_events (
    id               BIGSERIAL PRIMARY KEY,
    direction        TEXT NOT NULL CHECK (direction IN ('OUTBOUND', 'INBOUND')),
    system_name      TEXT NOT NULL CHECK (system_name IN ('ERP', 'LIMS', 'SERIALIZATION')),
    operation        TEXT NOT NULL,
    idempotency_key  TEXT NOT NULL UNIQUE,
    correlation_id   TEXT NOT NULL,
    entity_type      TEXT,
    entity_id        TEXT,
    status           TEXT NOT NULL CHECK (status IN ('ACCEPTED', 'COMPLETED', 'FAILED', 'DUPLICATE')),
    request_payload  JSONB NOT NULL,
    response_payload JSONB,
    error_message    TEXT,
    actor_id         TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_integration_events_system_created
    ON mes.integration_events (system_name, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_integration_events_correlation
    ON mes.integration_events (correlation_id);

CREATE TABLE IF NOT EXISTS mes.serialization_codes (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    sgtin           TEXT NOT NULL UNIQUE,
    gtin            TEXT NOT NULL,
    serial_number   TEXT NOT NULL,
    batch_number    TEXT NOT NULL,
    status          TEXT NOT NULL CHECK (status IN ('ORDERED', 'UTILIZED', 'AGGREGATED', 'DROPPED_OUT')),
    parent_sscc     TEXT,
    container_level TEXT CHECK (container_level IN ('CASE', 'PALLET')),
    dropout_reason  TEXT,
    issued_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_serialization_codes_batch_status
    ON mes.serialization_codes (batch_number, status);

CREATE INDEX IF NOT EXISTS idx_serialization_codes_parent_sscc
    ON mes.serialization_codes (parent_sscc);

CREATE TABLE IF NOT EXISTS mes.gmp_reports (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    report_type        TEXT NOT NULL CHECK (report_type IN ('BATCH_DOSSIER', 'GENEALOGY', 'DEVIATIONS', 'AUDIT_EXPORT')),
    batch_id           UUID REFERENCES mes.batch_orders(id),
    batch_number       TEXT,
    payload_json       JSONB NOT NULL,
    payload_sha256     TEXT NOT NULL,
    signature_b64      TEXT NOT NULL,
    crypto_algorithm   TEXT NOT NULL,
    crypto_key_version TEXT NOT NULL,
    generated_by       TEXT NOT NULL,
    audit_record_id    BIGINT REFERENCES mes.audit_trail(id),
    generated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_gmp_reports_type_batch_created
    ON mes.gmp_reports (report_type, batch_number, generated_at DESC);

-- Запрет изменения, удаления и очистки неизменяемых журналов интеграций и архива регламентных отчётов GMP.
DROP TRIGGER IF EXISTS trg_integration_events_immutable ON mes.integration_events;
CREATE TRIGGER trg_integration_events_immutable
    BEFORE UPDATE OR DELETE OR TRUNCATE ON mes.integration_events
    FOR EACH STATEMENT EXECUTE FUNCTION mes.forbid_append_only_mutation();

DROP TRIGGER IF EXISTS trg_gmp_reports_immutable ON mes.gmp_reports;
CREATE TRIGGER trg_gmp_reports_immutable
    BEFORE UPDATE OR DELETE OR TRUNCATE ON mes.gmp_reports
    FOR EACH STATEMENT EXECUTE FUNCTION mes.forbid_append_only_mutation();

-- Права роли приложения mes_app (принцип минимальных привилегий).
REVOKE ALL ON TABLE
    mes.integration_events,
    mes.serialization_codes,
    mes.gmp_reports
FROM PUBLIC;

GRANT SELECT, INSERT ON TABLE
    mes.integration_events,
    mes.gmp_reports
TO mes_app;

GRANT USAGE, SELECT ON SEQUENCE
    mes.integration_events_id_seq
TO mes_app;

GRANT SELECT, INSERT, UPDATE ON TABLE
    mes.serialization_codes
TO mes_app;

COMMIT;
