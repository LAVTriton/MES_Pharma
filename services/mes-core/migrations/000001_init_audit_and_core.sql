-- MES_Pharma: начальная схема (Этап 0)
-- Неизменяемый журнал аудита (append-only) и базовые объекты ядра.

BEGIN;

CREATE SCHEMA IF NOT EXISTS mes;

CREATE TABLE mes.audit_trail (
    id                  BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    occurred_at         TIMESTAMPTZ  NOT NULL DEFAULT clock_timestamp(),
    actor_guid          UUID         NOT NULL,
    actor_login         TEXT         NOT NULL,
    terminal_id         TEXT,
    client_ip           INET,
    entity_type         TEXT         NOT NULL,
    entity_id           TEXT         NOT NULL,
    action              TEXT         NOT NULL,
    old_value           JSONB,
    new_value           JSONB,
    reason              TEXT,
    prev_hash           CHAR(64)     NOT NULL,
    record_hash         CHAR(64)     NOT NULL UNIQUE,
    external_anchor_ref TEXT,
    CONSTRAINT audit_hash_format CHECK (record_hash ~ '^[0-9a-f]{64}$' AND prev_hash ~ '^[0-9a-f]{64}$')
);

CREATE INDEX audit_trail_entity_idx ON mes.audit_trail (entity_type, entity_id, occurred_at);

-- Запрет изменения и удаления записей журнала аудита.
CREATE OR REPLACE FUNCTION mes.audit_trail_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_trail является неизменяемым: операция % запрещена', TG_OP
        USING ERRCODE = 'insufficient_privilege';
END;
$$;

CREATE TRIGGER audit_trail_no_update_delete
    BEFORE UPDATE OR DELETE ON mes.audit_trail
    FOR EACH ROW EXECUTE FUNCTION mes.audit_trail_immutable();

CREATE TRIGGER audit_trail_no_truncate
    BEFORE TRUNCATE ON mes.audit_trail
    FOR EACH STATEMENT EXECUTE FUNCTION mes.audit_trail_immutable();

-- Якорение блоков журнала аудита (подпись Vault Transit, ссылка SIEM/WORM).
CREATE TABLE mes.audit_anchor (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    from_record_id  BIGINT      NOT NULL REFERENCES mes.audit_trail(id),
    to_record_id    BIGINT      NOT NULL REFERENCES mes.audit_trail(id),
    root_hash       CHAR(64)    NOT NULL,
    signature       TEXT        NOT NULL,
    key_version     TEXT        NOT NULL,
    external_ref    TEXT,
    anchored_at     TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

CREATE TRIGGER audit_anchor_no_update_delete
    BEFORE UPDATE OR DELETE ON mes.audit_anchor
    FOR EACH ROW EXECUTE FUNCTION mes.audit_trail_immutable();

CREATE TRIGGER audit_anchor_no_truncate
    BEFORE TRUNCATE ON mes.audit_anchor
    FOR EACH STATEMENT EXECUTE FUNCTION mes.audit_trail_immutable();

-- Роль приложения: только чтение и добавление в журнал аудита.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'mes_app') THEN
        CREATE ROLE mes_app NOLOGIN;
    END IF;
END
$$;
REVOKE ALL ON mes.audit_trail, mes.audit_anchor FROM PUBLIC;
GRANT USAGE ON SCHEMA mes TO mes_app;
GRANT SELECT, INSERT ON mes.audit_trail, mes.audit_anchor TO mes_app;

COMMIT;
