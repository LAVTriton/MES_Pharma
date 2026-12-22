-- Миграция 000003: базовые производственные модули Этапа 2 (Оборудование и помещения, Рецептуры MBR, Движение сырья и статусы качества).
-- Все журналы (equipment_elogbook, inventory_movements) защищены от UPDATE/DELETE/TRUNCATE (ALCOA+, 21 CFR Part 11).

BEGIN;

CREATE OR REPLACE FUNCTION mes.forbid_append_only_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'Таблица %.% защищена в режиме append-only: операции UPDATE, DELETE и TRUNCATE запрещены (21 CFR Part 11 / ALCOA+)',
        TG_TABLE_SCHEMA, TG_TABLE_NAME
        USING ERRCODE = 'insufficient_privilege';
END;
$$ LANGUAGE plpgsql;

-- 1. Помещения и весовые кабины (иерархия ISA-95).
CREATE TABLE IF NOT EXISTS mes.rooms (
    id                TEXT PRIMARY KEY,
    site_code         TEXT NOT NULL,
    area_code         TEXT NOT NULL,
    code              TEXT NOT NULL UNIQUE,
    name              TEXT NOT NULL,
    clean_class       TEXT NOT NULL,
    status            TEXT NOT NULL CHECK (status IN ('CLEAN', 'DIRTY', 'IN_USE', 'OUT_OF_SERVICE', 'CALIBRATION_EXPIRED')),
    clean_hold_until  TIMESTAMPTZ,
    dirty_hold_until  TIMESTAMPTZ,
    cleared_for_batch TEXT,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 2. Единицы производственного оборудования (весы, смесители, принтеры этикеток и др.).
CREATE TABLE IF NOT EXISTS mes.equipment (
    id                  TEXT PRIMARY KEY,
    room_id             TEXT NOT NULL REFERENCES mes.rooms(id),
    code                TEXT NOT NULL UNIQUE,
    name                TEXT NOT NULL,
    kind                TEXT NOT NULL,
    manufacturer        TEXT NOT NULL DEFAULT '',
    serial_number       TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL CHECK (status IN ('CLEAN', 'DIRTY', 'IN_USE', 'OUT_OF_SERVICE', 'CALIBRATION_EXPIRED')),
    clean_hold_until    TIMESTAMPTZ,
    dirty_hold_until    TIMESTAMPTZ,
    last_calibration_at TIMESTAMPTZ,
    calibration_due_at  TIMESTAMPTZ,
    cleared_for_batch   TEXT,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_equipment_room_id ON mes.equipment (room_id);
CREATE INDEX IF NOT EXISTS idx_equipment_status ON mes.equipment (status);
CREATE INDEX IF NOT EXISTS idx_equipment_calibration_due ON mes.equipment (calibration_due_at);

-- 3. Неизменяемый электронный журнал оборудования (eLogbook, append-only).
CREATE TABLE IF NOT EXISTS mes.equipment_elogbook (
    seq             BIGSERIAL PRIMARY KEY,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    target_type     TEXT NOT NULL CHECK (target_type IN ('ROOM', 'EQUIPMENT')),
    target_id       TEXT NOT NULL,
    batch_number    TEXT,
    event_type      TEXT NOT NULL,
    old_status      TEXT,
    new_status      TEXT,
    actor_guid      TEXT NOT NULL,
    actor_login     TEXT NOT NULL,
    actor_role      TEXT NOT NULL,
    details         JSONB NOT NULL DEFAULT '{}'::jsonb,
    audit_record_id BIGINT REFERENCES mes.audit_trail(id)
);

CREATE INDEX IF NOT EXISTS idx_elogbook_target_time ON mes.equipment_elogbook (target_id, occurred_at);
CREATE INDEX IF NOT EXISTS idx_elogbook_batch ON mes.equipment_elogbook (batch_number);

DROP TRIGGER IF EXISTS trg_elogbook_no_update_delete ON mes.equipment_elogbook;
CREATE TRIGGER trg_elogbook_no_update_delete
    BEFORE UPDATE OR DELETE ON mes.equipment_elogbook
    FOR EACH ROW EXECUTE FUNCTION mes.forbid_append_only_mutation();

DROP TRIGGER IF EXISTS trg_elogbook_no_truncate ON mes.equipment_elogbook;
CREATE TRIGGER trg_elogbook_no_truncate
    BEFORE TRUNCATE ON mes.equipment_elogbook
    FOR EACH STATEMENT EXECUTE FUNCTION mes.forbid_append_only_mutation();

-- 4. Акты Hard-Gated Line Clearance с двойной электронной подписью («четыре глаза»).
CREATE TABLE IF NOT EXISTS mes.line_clearances (
    id                     UUID PRIMARY KEY,
    batch_number           TEXT NOT NULL,
    room_id                TEXT NOT NULL REFERENCES mes.rooms(id),
    equipment_id           TEXT NOT NULL REFERENCES mes.equipment(id),
    checklist              JSONB NOT NULL,
    passed                 BOOLEAN NOT NULL,
    performer_id           TEXT NOT NULL,
    performer_signature_id UUID NOT NULL REFERENCES mes.electronic_signatures(id),
    verifier_id            TEXT NOT NULL,
    verifier_signature_id  UUID NOT NULL REFERENCES mes.electronic_signatures(id),
    cleared_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at             TIMESTAMPTZ NOT NULL,
    CONSTRAINT chk_line_clearance_four_eyes CHECK (performer_id <> verifier_id AND performer_signature_id <> verifier_signature_id)
);

CREATE INDEX IF NOT EXISTS idx_line_clearances_batch_eq ON mes.line_clearances (equipment_id, batch_number, cleared_at DESC);

-- 5. Мастер-рецептуры (ISA-88 Master Batch Record).
CREATE TABLE IF NOT EXISTS mes.mbr_recipes (
    id                    UUID PRIMARY KEY,
    code                  TEXT NOT NULL,
    product_code          TEXT NOT NULL,
    product_name          TEXT NOT NULL,
    dosage_form           TEXT NOT NULL,
    version_major         INT NOT NULL CHECK (version_major >= 0),
    version_minor         INT NOT NULL CHECK (version_minor >= 0),
    status                TEXT NOT NULL CHECK (status IN ('DRAFT', 'IN_REVIEW', 'APPROVED', 'SUPERSEDED', 'OBSOLETE')),
    blocks                JSONB NOT NULL,
    created_by            TEXT NOT NULL,
    approved_by           TEXT,
    approval_signature_id UUID REFERENCES mes.electronic_signatures(id),
    approved_at           TIMESTAMPTZ,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (code, version_major, version_minor)
);

CREATE INDEX IF NOT EXISTS idx_mbr_recipes_code_status ON mes.mbr_recipes (code, status);

-- 6. Партии сырья и материалов с данными сертификата анализа (CoA).
CREATE TABLE IF NOT EXISTS mes.material_lots (
    id                  UUID PRIMARY KEY,
    material_code       TEXT NOT NULL,
    material_name       TEXT NOT NULL,
    supplier_lot        TEXT NOT NULL,
    internal_lot        TEXT NOT NULL UNIQUE,
    quality_status      TEXT NOT NULL CHECK (quality_status IN ('QUARANTINE', 'APPROVED', 'REJECTED', 'EXPIRED')),
    coa_number          TEXT NOT NULL DEFAULT '',
    assay_percent       NUMERIC(6, 3) NOT NULL CHECK (assay_percent > 0 AND assay_percent <= 100),
    moisture_percent    NUMERIC(6, 3) NOT NULL DEFAULT 0 CHECK (moisture_percent >= 0 AND moisture_percent < 100),
    potency_basis       TEXT NOT NULL DEFAULT 'AS_IS' CHECK (potency_basis IN ('AS_IS', 'ANHYDROUS', 'DRIED')),
    manufactured_at     DATE NOT NULL,
    expiry_date         DATE NOT NULL,
    retest_date         DATE,
    status_changed_by   TEXT,
    status_signature_id UUID REFERENCES mes.electronic_signatures(id),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_material_lots_fefo ON mes.material_lots (material_code, quality_status, expiry_date);

-- 7. Тарные места (Handling Units, совместимость с SAP EWM HU и GS1 SSCC/GTIN).
CREATE TABLE IF NOT EXISTS mes.handling_units (
    id                  UUID PRIMARY KEY,
    hu_code             TEXT NOT NULL UNIQUE,
    sscc                TEXT,
    gtin                TEXT,
    lot_id              UUID NOT NULL REFERENCES mes.material_lots(id),
    material_code       TEXT NOT NULL,
    quantity_mg         BIGINT NOT NULL CHECK (quantity_mg >= 0),
    initial_quantity_mg BIGINT NOT NULL CHECK (initial_quantity_mg >= 0),
    storage_zone        TEXT NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_handling_units_lot ON mes.handling_units (lot_id);
CREATE INDEX IF NOT EXISTS idx_handling_units_material ON mes.handling_units (material_code);

-- 8. Неизменяемый журнал движений сырья (append-only, прослеживаемость Genealogy).
CREATE TABLE IF NOT EXISTS mes.inventory_movements (
    seq              BIGSERIAL PRIMARY KEY,
    occurred_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    movement_type    TEXT NOT NULL CHECK (movement_type IN ('RECEIPT', 'ISSUE_TO_BATCH', 'RETURN_FROM_BATCH', 'SCRAP')),
    hu_id            UUID NOT NULL REFERENCES mes.handling_units(id),
    hu_code          TEXT NOT NULL,
    lot_id           UUID NOT NULL REFERENCES mes.material_lots(id),
    internal_lot     TEXT NOT NULL,
    material_code    TEXT NOT NULL,
    batch_number     TEXT,
    quantity_mg      BIGINT NOT NULL CHECK (quantity_mg > 0),
    balance_after_mg BIGINT NOT NULL CHECK (balance_after_mg >= 0),
    actor_guid       TEXT NOT NULL,
    actor_login      TEXT NOT NULL,
    reason           TEXT NOT NULL,
    audit_record_id  BIGINT REFERENCES mes.audit_trail(id)
);

CREATE INDEX IF NOT EXISTS idx_inventory_movements_batch ON mes.inventory_movements (batch_number);
CREATE INDEX IF NOT EXISTS idx_inventory_movements_lot ON mes.inventory_movements (lot_id);
CREATE INDEX IF NOT EXISTS idx_inventory_movements_hu ON mes.inventory_movements (hu_id);

DROP TRIGGER IF EXISTS trg_inventory_movements_no_update_delete ON mes.inventory_movements;
CREATE TRIGGER trg_inventory_movements_no_update_delete
    BEFORE UPDATE OR DELETE ON mes.inventory_movements
    FOR EACH ROW EXECUTE FUNCTION mes.forbid_append_only_mutation();

DROP TRIGGER IF EXISTS trg_inventory_movements_no_truncate ON mes.inventory_movements;
CREATE TRIGGER trg_inventory_movements_no_truncate
    BEFORE TRUNCATE ON mes.inventory_movements
    FOR EACH STATEMENT EXECUTE FUNCTION mes.forbid_append_only_mutation();

-- Права роли приложения mes_app (принцип минимальных привилегий).
REVOKE ALL ON TABLE
    mes.rooms,
    mes.equipment,
    mes.equipment_elogbook,
    mes.line_clearances,
    mes.mbr_recipes,
    mes.material_lots,
    mes.handling_units,
    mes.inventory_movements
FROM PUBLIC;

GRANT SELECT, INSERT, UPDATE ON TABLE
    mes.rooms,
    mes.equipment,
    mes.line_clearances,
    mes.mbr_recipes,
    mes.material_lots,
    mes.handling_units
TO mes_app;

GRANT SELECT, INSERT ON TABLE
    mes.equipment_elogbook,
    mes.inventory_movements
TO mes_app;

GRANT USAGE, SELECT ON SEQUENCE
    mes.equipment_elogbook_seq_seq,
    mes.inventory_movements_seq_seq
TO mes_app;

COMMIT;
