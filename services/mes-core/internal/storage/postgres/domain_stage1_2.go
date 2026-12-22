package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
)

// SaveSignature выполняет append-only вставку электронной подписи в mes.electronic_signatures.
func (s *Store) SaveSignature(ctx context.Context, rec esign.SignatureRecord) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.electronic_signatures (
			id, signer_id, signer_full_name, signer_role, meaning, reason,
			entity_type, entity_id, payload_hash, signed_at_utc, signature,
			key_version, parent_signature_id, audit_record_id
		) VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::uuid,$14)`,
		rec.ID, rec.SignerID, rec.SignerFullName, string(rec.SignerRole), string(rec.Meaning),
		rec.Reason, rec.EntityType, rec.EntityID, rec.PayloadHash, rec.SignedAtUTC.UTC(),
		rec.Signature, rec.KeyVersion, nullStr(rec.ParentSignatureID), s.resolveAuditID(ctx, rec.AuditRecordID),
	)
	if err != nil {
		return fmt.Errorf("INSERT mes.electronic_signatures: %w", err)
	}
	return nil
}

// LoadSignatures загружает все электронные подписи для гидратации при запуске.
func (s *Store) LoadSignatures(ctx context.Context) ([]esign.SignatureRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, signer_id, signer_full_name, signer_role, meaning, reason,
		       entity_type, entity_id, payload_hash, signed_at_utc, signature,
		       key_version, COALESCE(parent_signature_id::text, ''), COALESCE(audit_record_id, 0)
		FROM mes.electronic_signatures
		ORDER BY signed_at_utc ASC`)
	if err != nil {
		return nil, fmt.Errorf("SELECT mes.electronic_signatures: %w", err)
	}
	defer rows.Close()

	var out []esign.SignatureRecord
	for rows.Next() {
		var r esign.SignatureRecord
		var roleStr, meaningStr string
		if err := rows.Scan(
			&r.ID, &r.SignerID, &r.SignerFullName, &roleStr, &meaningStr, &r.Reason,
			&r.EntityType, &r.EntityID, &r.PayloadHash, &r.SignedAtUTC, &r.Signature,
			&r.KeyVersion, &r.ParentSignatureID, &r.AuditRecordID,
		); err != nil {
			return nil, err
		}
		r.SignerRole = auth.Role(roleStr)
		r.Meaning = esign.Meaning(meaningStr)
		r.SignedAtUTC = r.SignedAtUTC.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveRoom сохраняет или обновляет производственное помещение в mes.rooms.
func (s *Store) SaveRoom(ctx context.Context, room equipment.Room) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.rooms (
			id, site_code, area_code, code, name, clean_class, status,
			clean_hold_until, dirty_hold_until, cleared_for_batch, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name,
			clean_class = EXCLUDED.clean_class,
			status = EXCLUDED.status,
			clean_hold_until = EXCLUDED.clean_hold_until,
			dirty_hold_until = EXCLUDED.dirty_hold_until,
			cleared_for_batch = EXCLUDED.cleared_for_batch,
			updated_at = EXCLUDED.updated_at`,
		room.ID, room.SiteCode, room.AreaCode, room.Code, room.Name, room.CleanClass,
		string(room.Status), room.CleanHoldUntil, room.DirtyHoldUntil,
		nullStr(room.ClearedForBatch), room.UpdatedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("UPSERT mes.rooms: %w", err)
	}
	return nil
}

// SaveEquipment сохраняет или обновляет единицу оборудования в mes.equipment.
func (s *Store) SaveEquipment(ctx context.Context, eq equipment.Equipment) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.equipment (
			id, room_id, code, name, kind, manufacturer, serial_number, status,
			clean_hold_until, dirty_hold_until, last_calibration_at, calibration_due_at,
			cleared_for_batch, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name,
			status = EXCLUDED.status,
			clean_hold_until = EXCLUDED.clean_hold_until,
			dirty_hold_until = EXCLUDED.dirty_hold_until,
			last_calibration_at = EXCLUDED.last_calibration_at,
			calibration_due_at = EXCLUDED.calibration_due_at,
			cleared_for_batch = EXCLUDED.cleared_for_batch,
			updated_at = EXCLUDED.updated_at`,
		eq.ID, eq.RoomID, eq.Code, eq.Name, eq.Kind, nullStr(eq.Manufacturer),
		nullStr(eq.SerialNumber), string(eq.Status), eq.CleanHoldUntil, eq.DirtyHoldUntil,
		eq.LastCalibrationAt, eq.CalibrationDueAt, nullStr(eq.ClearedForBatch), eq.UpdatedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("UPSERT mes.equipment: %w", err)
	}
	return nil
}

// SaveLineClearance сохраняет запись проверки чистоты линии в mes.line_clearances.
func (s *Store) SaveLineClearance(ctx context.Context, lc equipment.LineClearance) error {
	checklistRaw, err := json.Marshal(lc.Checklist)
	if err != nil {
		return fmt.Errorf("сериализация чек-листа Line Clearance: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO mes.line_clearances (
			id, batch_number, room_id, equipment_id, checklist, passed,
			performer_id, performer_signature_id, verifier_id, verifier_signature_id,
			cleared_at, expires_at
		) VALUES ($1::uuid,$2,$3,$4,$5::jsonb,$6,$7,$8::uuid,$9,$10::uuid,$11,$12)`,
		lc.ID, lc.BatchNumber, lc.RoomID, lc.EquipmentID, string(checklistRaw), lc.Passed,
		lc.PerformerID, lc.PerformerSignatureID, lc.VerifierID, lc.VerifierSignatureID,
		lc.ClearedAt.UTC(), lc.ExpiresAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("INSERT mes.line_clearances: %w", err)
	}
	return nil
}

// AppendLogEntry выполняет append-only вставку в mes.equipment_elogbook.
func (s *Store) AppendLogEntry(ctx context.Context, entry equipment.LogEntry) (int64, error) {
	detailsRaw, err := json.Marshal(entry.Details)
	if err != nil {
		detailsRaw = []byte("{}")
	}
	var seq int64
	err = s.pool.QueryRow(ctx, `
		INSERT INTO mes.equipment_elogbook (
			occurred_at, target_type, target_id, batch_number, event_type,
			old_status, new_status, actor_guid, actor_login, actor_role, details, audit_record_id
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::jsonb,$12)
		RETURNING seq`,
		entry.OccurredAt.UTC(), entry.TargetType, entry.TargetID, nullStr(entry.BatchNumber),
		entry.EventType, nullStr(string(entry.OldStatus)), nullStr(string(entry.NewStatus)),
		entry.ActorGUID, entry.ActorLogin, entry.ActorRole, string(detailsRaw),
		s.resolveAuditID(ctx, entry.AuditRecordID),
	).Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("INSERT mes.equipment_elogbook: %w", err)
	}
	return seq, nil
}

// LoadEquipmentState загружает помещения, оборудование, Line Clearance и eLogbook.
func (s *Store) LoadEquipmentState(ctx context.Context) ([]equipment.Room, []equipment.Equipment, []equipment.LineClearance, []equipment.LogEntry, error) {
	rRows, err := s.pool.Query(ctx, `
		SELECT id, site_code, area_code, code, name, clean_class, status,
		       clean_hold_until, dirty_hold_until, COALESCE(cleared_for_batch, ''), updated_at
		FROM mes.rooms ORDER BY id ASC`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("SELECT mes.rooms: %w", err)
	}
	defer rRows.Close()
	var rooms []equipment.Room
	for rRows.Next() {
		var r equipment.Room
		var st string
		if err := rRows.Scan(&r.ID, &r.SiteCode, &r.AreaCode, &r.Code, &r.Name, &r.CleanClass, &st,
			&r.CleanHoldUntil, &r.DirtyHoldUntil, &r.ClearedForBatch, &r.UpdatedAt); err != nil {
			return nil, nil, nil, nil, err
		}
		r.Status = equipment.Status(st)
		r.UpdatedAt = r.UpdatedAt.UTC()
		rooms = append(rooms, r)
	}
	if err := rRows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}

	eRows, err := s.pool.Query(ctx, `
		SELECT id, room_id, code, name, kind, COALESCE(manufacturer, ''), COALESCE(serial_number, ''),
		       status, clean_hold_until, dirty_hold_until, last_calibration_at, calibration_due_at,
		       COALESCE(cleared_for_batch, ''), updated_at
		FROM mes.equipment ORDER BY id ASC`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("SELECT mes.equipment: %w", err)
	}
	defer eRows.Close()
	var eqs []equipment.Equipment
	for eRows.Next() {
		var eq equipment.Equipment
		var st string
		if err := eRows.Scan(&eq.ID, &eq.RoomID, &eq.Code, &eq.Name, &eq.Kind, &eq.Manufacturer, &eq.SerialNumber,
			&st, &eq.CleanHoldUntil, &eq.DirtyHoldUntil, &eq.LastCalibrationAt, &eq.CalibrationDueAt,
			&eq.ClearedForBatch, &eq.UpdatedAt); err != nil {
			return nil, nil, nil, nil, err
		}
		eq.Status = equipment.Status(st)
		eq.UpdatedAt = eq.UpdatedAt.UTC()
		eqs = append(eqs, eq)
	}
	if err := eRows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}

	lcRows, err := s.pool.Query(ctx, `
		SELECT id::text, batch_number, room_id, equipment_id, checklist::text, passed,
		       performer_id, performer_signature_id::text, verifier_id, verifier_signature_id::text,
		       cleared_at, expires_at
		FROM mes.line_clearances ORDER BY cleared_at ASC`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("SELECT mes.line_clearances: %w", err)
	}
	defer lcRows.Close()
	var lcs []equipment.LineClearance
	for lcRows.Next() {
		var lc equipment.LineClearance
		var clRaw string
		if err := lcRows.Scan(&lc.ID, &lc.BatchNumber, &lc.RoomID, &lc.EquipmentID, &clRaw, &lc.Passed,
			&lc.PerformerID, &lc.PerformerSignatureID, &lc.VerifierID, &lc.VerifierSignatureID,
			&lc.ClearedAt, &lc.ExpiresAt); err != nil {
			return nil, nil, nil, nil, err
		}
		_ = json.Unmarshal([]byte(clRaw), &lc.Checklist)
		lc.ClearedAt = lc.ClearedAt.UTC()
		lc.ExpiresAt = lc.ExpiresAt.UTC()
		lcs = append(lcs, lc)
	}
	if err := lcRows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}

	lRows, err := s.pool.Query(ctx, `
		SELECT seq, occurred_at, target_type, target_id, COALESCE(batch_number, ''), event_type,
		       COALESCE(old_status, ''), COALESCE(new_status, ''), actor_guid, actor_login, actor_role,
		       COALESCE(details::text, '{}'), COALESCE(audit_record_id, 0)
		FROM mes.equipment_elogbook ORDER BY seq ASC`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("SELECT mes.equipment_elogbook: %w", err)
	}
	defer lRows.Close()
	var logs []equipment.LogEntry
	for lRows.Next() {
		var e equipment.LogEntry
		var oldSt, newSt, detRaw string
		if err := lRows.Scan(&e.Seq, &e.OccurredAt, &e.TargetType, &e.TargetID, &e.BatchNumber, &e.EventType,
			&oldSt, &newSt, &e.ActorGUID, &e.ActorLogin, &e.ActorRole, &detRaw, &e.AuditRecordID); err != nil {
			return nil, nil, nil, nil, err
		}
		e.OldStatus = equipment.Status(oldSt)
		e.NewStatus = equipment.Status(newSt)
		e.OccurredAt = e.OccurredAt.UTC()
		_ = json.Unmarshal([]byte(detRaw), &e.Details)
		logs = append(logs, e)
	}
	return rooms, eqs, lcs, logs, lRows.Err()
}

// SaveRecipe сохраняет или обновляет мастер-рецептуру MBR в mes.mbr_recipes.
func (s *Store) SaveRecipe(ctx context.Context, rec recipes.MasterRecipe) error {
	blocksRaw, err := json.Marshal(rec.Blocks)
	if err != nil {
		return fmt.Errorf("сериализация блоков рецептуры: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO mes.mbr_recipes (
			id, code, product_code, product_name, dosage_form, version_major, version_minor,
			status, blocks, created_by, approved_by, approval_signature_id, approved_at,
			created_at, updated_at
		) VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11,$12::uuid,$13,$14,$15)
		ON CONFLICT (id) DO UPDATE SET
			status = EXCLUDED.status,
			blocks = EXCLUDED.blocks,
			approved_by = EXCLUDED.approved_by,
			approval_signature_id = EXCLUDED.approval_signature_id,
			approved_at = EXCLUDED.approved_at,
			updated_at = EXCLUDED.updated_at`,
		rec.ID, rec.Code, rec.ProductCode, rec.ProductName, rec.DosageForm,
		rec.VersionMajor, rec.VersionMinor, string(rec.Status), string(blocksRaw),
		rec.CreatedBy, nullStr(rec.ApprovedBy), nullStr(rec.ApprovalSignatureID),
		rec.ApprovedAt, rec.CreatedAt.UTC(), rec.UpdatedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("UPSERT mes.mbr_recipes: %w", err)
	}
	return nil
}

// LoadRecipes загружает все мастер-рецептуры MBR из mes.mbr_recipes.
func (s *Store) LoadRecipes(ctx context.Context) ([]recipes.MasterRecipe, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, code, product_code, product_name, dosage_form, version_major, version_minor,
		       status, blocks::text, created_by, COALESCE(approved_by, ''),
		       COALESCE(approval_signature_id::text, ''), approved_at, created_at, updated_at
		FROM mes.mbr_recipes ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("SELECT mes.mbr_recipes: %w", err)
	}
	defer rows.Close()
	var out []recipes.MasterRecipe
	for rows.Next() {
		var r recipes.MasterRecipe
		var st, blocksRaw string
		if err := rows.Scan(&r.ID, &r.Code, &r.ProductCode, &r.ProductName, &r.DosageForm,
			&r.VersionMajor, &r.VersionMinor, &st, &blocksRaw, &r.CreatedBy, &r.ApprovedBy,
			&r.ApprovalSignatureID, &r.ApprovedAt, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Status = recipes.Lifecycle(st)
		r.CreatedAt = r.CreatedAt.UTC()
		r.UpdatedAt = r.UpdatedAt.UTC()
		_ = json.Unmarshal([]byte(blocksRaw), &r.Blocks)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveLot сохраняет или обновляет партию сырья в mes.material_lots.
func (s *Store) SaveLot(ctx context.Context, lot inventory.MaterialLot) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.material_lots (
			id, material_code, material_name, supplier_lot, internal_lot, quality_status,
			coa_number, assay_percent, moisture_percent, potency_basis,
			manufactured_at, expiry_date, retest_date, status_changed_by, status_signature_id,
			created_at, updated_at
		) VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15::uuid,$16,$17)
		ON CONFLICT (id) DO UPDATE SET
			quality_status = EXCLUDED.quality_status,
			status_changed_by = EXCLUDED.status_changed_by,
			status_signature_id = EXCLUDED.status_signature_id,
			updated_at = EXCLUDED.updated_at`,
		lot.ID, lot.MaterialCode, lot.MaterialName, lot.SupplierLot, lot.InternalLot,
		string(lot.QualityStatus), lot.CoA.Number, lot.CoA.AssayPercent, lot.CoA.MoisturePercent,
		lot.CoA.PotencyBasis, lot.ManufacturedAt.UTC(), lot.ExpiryDate.UTC(), lot.RetestDate,
		nullStr(lot.StatusChangedBy), nullStr(lot.StatusSignatureID),
		lot.CreatedAt.UTC(), lot.UpdatedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("UPSERT mes.material_lots: %w", err)
	}
	return nil
}

// SaveHU сохраняет или обновляет тарное место HU в mes.handling_units.
func (s *Store) SaveHU(ctx context.Context, hu inventory.HandlingUnit) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.handling_units (
			id, hu_code, sscc, gtin, lot_id, material_code, quantity_mg,
			initial_quantity_mg, storage_zone, created_at, updated_at
		) VALUES ($1::uuid,$2,$3,$4,$5::uuid,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (id) DO UPDATE SET
			quantity_mg = EXCLUDED.quantity_mg,
			storage_zone = EXCLUDED.storage_zone,
			updated_at = EXCLUDED.updated_at`,
		hu.ID, hu.HUCode, nullStr(hu.SSCC), nullStr(hu.GTIN), hu.LotID, hu.MaterialCode,
		hu.QuantityMg, hu.InitialQuantityMg, hu.StorageZone, hu.CreatedAt.UTC(), hu.UpdatedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("UPSERT mes.handling_units: %w", err)
	}
	return nil
}

// AppendMovement выполняет append-only вставку движения сырья в mes.inventory_movements.
func (s *Store) AppendMovement(ctx context.Context, mv inventory.Movement) (int64, error) {
	var seq int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO mes.inventory_movements (
			occurred_at, movement_type, hu_id, hu_code, lot_id, internal_lot, material_code,
			batch_number, quantity_mg, balance_after_mg, actor_guid, actor_login, reason, audit_record_id
		) VALUES ($1,$2,$3::uuid,$4,$5::uuid,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING seq`,
		mv.OccurredAt.UTC(), string(mv.Type), mv.HUID, mv.HUCode, mv.LotID, mv.InternalLot,
		mv.MaterialCode, nullStr(mv.BatchNumber), mv.QuantityMg, mv.BalanceAfterMg,
		mv.ActorGUID, mv.ActorLogin, mv.Reason, s.resolveAuditID(ctx, mv.AuditRecordID),
	).Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("INSERT mes.inventory_movements: %w", err)
	}
	return seq, nil
}

// LoadInventoryState загружает партии сырья, тарные места HU и журнал движений.
func (s *Store) LoadInventoryState(ctx context.Context) ([]inventory.MaterialLot, []inventory.HandlingUnit, []inventory.Movement, error) {
	lRows, err := s.pool.Query(ctx, `
		SELECT id::text, material_code, material_name, supplier_lot, internal_lot, quality_status,
		       coa_number, assay_percent::float8, moisture_percent::float8, potency_basis,
		       manufactured_at, expiry_date, retest_date, COALESCE(status_changed_by, ''),
		       COALESCE(status_signature_id::text, ''), created_at, updated_at
		FROM mes.material_lots ORDER BY created_at ASC`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("SELECT mes.material_lots: %w", err)
	}
	defer lRows.Close()
	var lots []inventory.MaterialLot
	for lRows.Next() {
		var l inventory.MaterialLot
		var st string
		var mfg, exp time.Time
		if err := lRows.Scan(&l.ID, &l.MaterialCode, &l.MaterialName, &l.SupplierLot, &l.InternalLot, &st,
			&l.CoA.Number, &l.CoA.AssayPercent, &l.CoA.MoisturePercent, &l.CoA.PotencyBasis,
			&mfg, &exp, &l.RetestDate, &l.StatusChangedBy, &l.StatusSignatureID,
			&l.CreatedAt, &l.UpdatedAt); err != nil {
			return nil, nil, nil, err
		}
		l.QualityStatus = inventory.QualityStatus(st)
		l.ManufacturedAt = mfg.UTC()
		l.ExpiryDate = exp.UTC()
		l.CreatedAt = l.CreatedAt.UTC()
		l.UpdatedAt = l.UpdatedAt.UTC()
		lots = append(lots, l)
	}
	if err := lRows.Err(); err != nil {
		return nil, nil, nil, err
	}

	hRows, err := s.pool.Query(ctx, `
		SELECT id::text, hu_code, COALESCE(sscc, ''), COALESCE(gtin, ''), lot_id::text,
		       material_code, quantity_mg, initial_quantity_mg, storage_zone, created_at, updated_at
		FROM mes.handling_units ORDER BY created_at ASC`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("SELECT mes.handling_units: %w", err)
	}
	defer hRows.Close()
	var hus []inventory.HandlingUnit
	for hRows.Next() {
		var h inventory.HandlingUnit
		if err := hRows.Scan(&h.ID, &h.HUCode, &h.SSCC, &h.GTIN, &h.LotID, &h.MaterialCode,
			&h.QuantityMg, &h.InitialQuantityMg, &h.StorageZone, &h.CreatedAt, &h.UpdatedAt); err != nil {
			return nil, nil, nil, err
		}
		h.CreatedAt = h.CreatedAt.UTC()
		h.UpdatedAt = h.UpdatedAt.UTC()
		hus = append(hus, h)
	}
	if err := hRows.Err(); err != nil {
		return nil, nil, nil, err
	}

	mRows, err := s.pool.Query(ctx, `
		SELECT seq, occurred_at, movement_type, hu_id::text, hu_code, lot_id::text, internal_lot,
		       material_code, COALESCE(batch_number, ''), quantity_mg, balance_after_mg,
		       actor_guid, actor_login, reason, COALESCE(audit_record_id, 0)
		FROM mes.inventory_movements ORDER BY seq ASC`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("SELECT mes.inventory_movements: %w", err)
	}
	defer mRows.Close()
	var mvs []inventory.Movement
	for mRows.Next() {
		var mv inventory.Movement
		var mt string
		if err := mRows.Scan(&mv.Seq, &mv.OccurredAt, &mt, &mv.HUID, &mv.HUCode, &mv.LotID,
			&mv.InternalLot, &mv.MaterialCode, &mv.BatchNumber, &mv.QuantityMg, &mv.BalanceAfterMg,
			&mv.ActorGUID, &mv.ActorLogin, &mv.Reason, &mv.AuditRecordID); err != nil {
			return nil, nil, nil, err
		}
		mv.Type = inventory.MovementType(mt)
		mv.OccurredAt = mv.OccurredAt.UTC()
		mvs = append(mvs, mv)
	}
	return lots, hus, mvs, mRows.Err()
}
