-- Миграция 000004: модули взвешивания и дозирования (Weigh & Dispense),
-- электронного маршрутного листа (eBR Execution), отклонений (Deviations) и выпуска серий QA.
-- Соответствие: GMP Annex 11, 21 CFR Part 11, ALCOA+ (append-only для производственных записей).

BEGIN;

-- 1. Производственные заказы на серию (Batch Orders), создаваемые строго из утверждённой MBR.
CREATE TABLE IF NOT EXISTS mes.batch_orders (
    id                   UUID PRIMARY KEY,
    batch_number         TEXT NOT NULL UNIQUE,
    recipe_id            UUID NOT NULL REFERENCES mes.mbr_recipes(id),
    recipe_code          TEXT NOT NULL,
    recipe_version       TEXT NOT NULL,
    product_code         TEXT NOT NULL,
    product_name         TEXT NOT NULL,
    status               TEXT NOT NULL CHECK (status IN ('PLANNED', 'IN_PROGRESS', 'PENDING_QA_RELEASE', 'RELEASED', 'REJECTED')),
    primary_equipment_id TEXT NOT NULL REFERENCES mes.equipment(id),
    room_id              TEXT NOT NULL REFERENCES mes.rooms(id),
    planned_size_mg      BIGINT NOT NULL CHECK (planned_size_mg > 0),
    created_by           TEXT NOT NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at           TIMESTAMPTZ,
    completed_at         TIMESTAMPTZ,
    released_at          TIMESTAMPTZ,
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_batch_orders_recipe ON mes.batch_orders (recipe_id);
CREATE INDEX IF NOT EXISTS idx_batch_orders_status ON mes.batch_orders (status);

-- 2. Неизменяемый журнал навесок (Weigh & Dispense, append-only).
CREATE TABLE IF NOT EXISTS mes.dispense_records (
    id                     UUID PRIMARY KEY,
    batch_id               UUID NOT NULL REFERENCES mes.batch_orders(id),
    batch_number           TEXT NOT NULL,
    recipe_id              UUID NOT NULL REFERENCES mes.mbr_recipes(id),
    step_code              TEXT NOT NULL,
    material_code          TEXT NOT NULL,
    lot_id                 UUID NOT NULL REFERENCES mes.material_lots(id),
    internal_lot           TEXT NOT NULL,
    hu_id                  UUID NOT NULL REFERENCES mes.handling_units(id),
    hu_code                TEXT NOT NULL,
    scale_id               TEXT NOT NULL REFERENCES mes.equipment(id),
    target_active_mg       BIGINT NOT NULL CHECK (target_active_mg > 0),
    compensated_target_mg  BIGINT NOT NULL CHECK (compensated_target_mg > 0),
    min_mg                 BIGINT NOT NULL CHECK (min_mg > 0),
    max_mg                 BIGINT NOT NULL CHECK (max_mg >= min_mg),
    net_mg                 BIGINT NOT NULL CHECK (net_mg > 0),
    tare_mg                BIGINT NOT NULL CHECK (tare_mg >= 0),
    gross_mg               BIGINT NOT NULL CHECK (gross_mg >= net_mg),
    unit                   TEXT NOT NULL,
    stable                 BOOLEAN NOT NULL,
    raw_frame              TEXT NOT NULL,
    zpl_label              TEXT NOT NULL,
    label_job_id           TEXT,
    inventory_movement_seq BIGINT NOT NULL REFERENCES mes.inventory_movements(seq),
    performer_id           TEXT NOT NULL,
    performer_signature_id UUID NOT NULL REFERENCES mes.electronic_signatures(id),
    verifier_id            TEXT,
    verifier_signature_id  UUID REFERENCES mes.electronic_signatures(id),
    audit_record_id        BIGINT REFERENCES mes.audit_trail(id),
    weighed_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_dispense_records_batch ON mes.dispense_records (batch_id);
CREATE INDEX IF NOT EXISTS idx_dispense_records_batch_number ON mes.dispense_records (batch_number);
CREATE INDEX IF NOT EXISTS idx_dispense_records_lot ON mes.dispense_records (lot_id);

DROP TRIGGER IF EXISTS trg_dispense_records_no_update_delete ON mes.dispense_records;
CREATE TRIGGER trg_dispense_records_no_update_delete
    BEFORE UPDATE OR DELETE ON mes.dispense_records
    FOR EACH ROW EXECUTE FUNCTION mes.forbid_append_only_mutation();

DROP TRIGGER IF EXISTS trg_dispense_records_no_truncate ON mes.dispense_records;
CREATE TRIGGER trg_dispense_records_no_truncate
    BEFORE TRUNCATE ON mes.dispense_records
    FOR EACH STATEMENT EXECUTE FUNCTION mes.forbid_append_only_mutation();

-- 3. Неизменяемые записи выполнения технологических шагов eBR (append-only).
CREATE TABLE IF NOT EXISTS mes.ebr_step_records (
    id                     UUID PRIMARY KEY,
    batch_id               UUID NOT NULL REFERENCES mes.batch_orders(id),
    batch_number           TEXT NOT NULL,
    sequence_no            INT NOT NULL,
    step_code              TEXT NOT NULL,
    block_type             TEXT NOT NULL,
    title                  TEXT NOT NULL,
    equipment_id           TEXT REFERENCES mes.equipment(id),
    ipc_results            JSONB NOT NULL DEFAULT '[]'::jsonb,
    ipc_passed             BOOLEAN NOT NULL,
    deviation_ids          JSONB NOT NULL DEFAULT '[]'::jsonb,
    performer_id           TEXT NOT NULL,
    performer_signature_id UUID NOT NULL REFERENCES mes.electronic_signatures(id),
    verifier_id            TEXT,
    verifier_signature_id  UUID REFERENCES mes.electronic_signatures(id),
    notes                  TEXT,
    audit_record_id        BIGINT REFERENCES mes.audit_trail(id),
    executed_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (batch_id, step_code)
);

CREATE INDEX IF NOT EXISTS idx_ebr_step_records_batch ON mes.ebr_step_records (batch_id, sequence_no);

DROP TRIGGER IF EXISTS trg_ebr_step_records_no_update_delete ON mes.ebr_step_records;
CREATE TRIGGER trg_ebr_step_records_no_update_delete
    BEFORE UPDATE OR DELETE ON mes.ebr_step_records
    FOR EACH ROW EXECUTE FUNCTION mes.forbid_append_only_mutation();

DROP TRIGGER IF EXISTS trg_ebr_step_records_no_truncate ON mes.ebr_step_records;
CREATE TRIGGER trg_ebr_step_records_no_truncate
    BEFORE TRUNCATE ON mes.ebr_step_records
    FOR EACH STATEMENT EXECUTE FUNCTION mes.forbid_append_only_mutation();

-- 4. Реестр производственных отклонений (Deviations) и CAPA-обоснований.
CREATE TABLE IF NOT EXISTS mes.deviations (
    id                      UUID PRIMARY KEY,
    deviation_number        TEXT NOT NULL UNIQUE,
    batch_id                UUID NOT NULL REFERENCES mes.batch_orders(id),
    batch_number            TEXT NOT NULL,
    step_code               TEXT NOT NULL,
    severity                TEXT NOT NULL CHECK (severity IN ('MINOR', 'MAJOR', 'CRITICAL')),
    status                  TEXT NOT NULL CHECK (status IN ('OPEN', 'CLOSED')),
    category                TEXT NOT NULL,
    description             TEXT NOT NULL,
    detected_value          TEXT,
    expected_range          TEXT,
    opened_by               TEXT NOT NULL,
    opened_at               TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    capa_justification      TEXT,
    resolution_action       TEXT,
    resolved_by             TEXT,
    resolution_signature_id UUID REFERENCES mes.electronic_signatures(id),
    resolved_at             TIMESTAMPTZ,
    audit_record_id         BIGINT REFERENCES mes.audit_trail(id)
);

CREATE INDEX IF NOT EXISTS idx_deviations_batch ON mes.deviations (batch_id, status);
CREATE INDEX IF NOT EXISTS idx_deviations_severity ON mes.deviations (severity, status);

-- 5. Неизменяемые решения QA о выпуске или браковке серии (append-only).
CREATE TABLE IF NOT EXISTS mes.batch_releases (
    id              UUID PRIMARY KEY,
    batch_id        UUID NOT NULL UNIQUE REFERENCES mes.batch_orders(id),
    batch_number    TEXT NOT NULL,
    decision        TEXT NOT NULL CHECK (decision IN ('RELEASED', 'REJECTED')),
    rbe_summary     JSONB NOT NULL,
    qa_actor_id     TEXT NOT NULL,
    qa_signature_id UUID NOT NULL REFERENCES mes.electronic_signatures(id),
    reason          TEXT NOT NULL,
    audit_record_id BIGINT REFERENCES mes.audit_trail(id),
    released_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_batch_releases_batch_number ON mes.batch_releases (batch_number);

DROP TRIGGER IF EXISTS trg_batch_releases_no_update_delete ON mes.batch_releases;
CREATE TRIGGER trg_batch_releases_no_update_delete
    BEFORE UPDATE OR DELETE ON mes.batch_releases
    FOR EACH ROW EXECUTE FUNCTION mes.forbid_append_only_mutation();

DROP TRIGGER IF EXISTS trg_batch_releases_no_truncate ON mes.batch_releases;
CREATE TRIGGER trg_batch_releases_no_truncate
    BEFORE TRUNCATE ON mes.batch_releases
    FOR EACH STATEMENT EXECUTE FUNCTION mes.forbid_append_only_mutation();

-- Права роли приложения mes_app (принцип минимальных привилегий).
REVOKE ALL ON TABLE
    mes.batch_orders,
    mes.dispense_records,
    mes.ebr_step_records,
    mes.deviations,
    mes.batch_releases
FROM PUBLIC;

GRANT SELECT, INSERT, UPDATE ON TABLE
    mes.batch_orders,
    mes.deviations
TO mes_app;

GRANT SELECT, INSERT ON TABLE
    mes.dispense_records,
    mes.ebr_step_records,
    mes.batch_releases
TO mes_app;

COMMIT;
