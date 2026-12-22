package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/ebr"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/integrations"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/reports"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/weighdispense"
)

// AppendDispenseRecord выполняет append-only вставку записи взвешивания в mes.dispense_records.
func (s *Store) AppendDispenseRecord(ctx context.Context, rec weighdispense.DispenseRecord) error {
	batchID := strings.TrimSpace(rec.BatchID)
	if batchID == "" {
		_ = s.pool.QueryRow(ctx, `SELECT id::text FROM mes.batch_orders WHERE batch_number = $1`, rec.BatchNumber).Scan(&batchID)
	}
	if batchID == "" {
		return fmt.Errorf("INSERT mes.dispense_records: не найден batch_id для серии %q", rec.BatchNumber)
	}

	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.dispense_records (
			id, batch_id, batch_number, recipe_id, step_code, material_code, lot_id, internal_lot,
			hu_id, hu_code, scale_id, target_active_mg, compensated_target_mg, min_mg, max_mg,
			net_mg, tare_mg, gross_mg, unit, stable, raw_frame, zpl_label, label_job_id,
			inventory_movement_seq, performer_id, performer_signature_id, verifier_id,
			verifier_signature_id, audit_record_id, weighed_at
		) VALUES (
			$1::uuid,$2::uuid,$3,$4::uuid,$5,$6,$7::uuid,$8,
			$9::uuid,$10,$11,$12,$13,$14,$15,
			$16,$17,$18,$19,$20,$21,$22,$23,
			$24,$25,$26::uuid,$27,$28::uuid,$29,$30
		)`,
		rec.ID, batchID, rec.BatchNumber, rec.RecipeID, rec.StepCode, rec.MaterialCode, rec.LotID, rec.InternalLot,
		rec.HUID, rec.HUCode, rec.ScaleID, rec.TargetActiveMg, rec.CompensatedTargetMg, rec.MinMg, rec.MaxMg,
		rec.NetMg, rec.TareMg, rec.GrossMg, rec.Unit, rec.Stable, rec.RawFrame, rec.ZPLLabel, nullStr(rec.LabelJobID),
		rec.InventoryMovementSeq, rec.PerformerID, rec.PerformerSignatureID, nullStr(rec.VerifierID),
		nullStr(rec.VerifierSignatureID), s.resolveAuditID(ctx, rec.AuditRecordID), rec.WeighedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("INSERT mes.dispense_records: %w", err)
	}
	return nil
}

// LoadDispenseRecords загружает записи взвешивания из mes.dispense_records.
func (s *Store) LoadDispenseRecords(ctx context.Context) ([]weighdispense.DispenseRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, batch_id::text, batch_number, recipe_id::text, step_code, material_code,
		       lot_id::text, internal_lot, hu_id::text, hu_code, scale_id,
		       target_active_mg, compensated_target_mg, min_mg, max_mg, net_mg, tare_mg, gross_mg,
		       unit, stable, raw_frame, zpl_label, COALESCE(label_job_id, ''),
		       inventory_movement_seq, performer_id, performer_signature_id::text,
		       COALESCE(verifier_id, ''), COALESCE(verifier_signature_id::text, ''),
		       COALESCE(audit_record_id, 0), weighed_at
		FROM mes.dispense_records ORDER BY weighed_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("SELECT mes.dispense_records: %w", err)
	}
	defer rows.Close()
	var out []weighdispense.DispenseRecord
	for rows.Next() {
		var r weighdispense.DispenseRecord
		if err := rows.Scan(
			&r.ID, &r.BatchID, &r.BatchNumber, &r.RecipeID, &r.StepCode, &r.MaterialCode,
			&r.LotID, &r.InternalLot, &r.HUID, &r.HUCode, &r.ScaleID,
			&r.TargetActiveMg, &r.CompensatedTargetMg, &r.MinMg, &r.MaxMg, &r.NetMg, &r.TareMg, &r.GrossMg,
			&r.Unit, &r.Stable, &r.RawFrame, &r.ZPLLabel, &r.LabelJobID,
			&r.InventoryMovementSeq, &r.PerformerID, &r.PerformerSignatureID,
			&r.VerifierID, &r.VerifierSignatureID, &r.AuditRecordID, &r.WeighedAt,
		); err != nil {
			return nil, err
		}
		r.WeighedAt = r.WeighedAt.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveBatchOrder сохраняет или обновляет производственную серию в mes.batch_orders.
func (s *Store) SaveBatchOrder(ctx context.Context, order ebr.BatchOrder) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.batch_orders (
			id, batch_number, recipe_id, recipe_code, recipe_version, product_code, product_name,
			status, primary_equipment_id, room_id, planned_size_mg, created_by,
			created_at, started_at, completed_at, released_at, updated_at
		) VALUES ($1::uuid,$2,$3::uuid,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
		ON CONFLICT (id) DO UPDATE SET
			status = EXCLUDED.status,
			started_at = EXCLUDED.started_at,
			completed_at = EXCLUDED.completed_at,
			released_at = EXCLUDED.released_at,
			updated_at = EXCLUDED.updated_at`,
		order.ID, order.BatchNumber, order.RecipeID, order.RecipeCode, order.RecipeVersion,
		order.ProductCode, order.ProductName, string(order.Status), order.PrimaryEquipmentID,
		order.RoomID, order.PlannedSizeMg, order.CreatedBy, order.CreatedAt.UTC(),
		order.StartedAt, order.CompletedAt, order.ReleasedAt, order.UpdatedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("UPSERT mes.batch_orders: %w", err)
	}
	return nil
}

// AppendStepRecord выполняет append-only вставку выполненного шага в mes.ebr_step_records.
func (s *Store) AppendStepRecord(ctx context.Context, rec ebr.StepRecord) error {
	ipcRaw, _ := json.Marshal(rec.IPCResults)
	if len(ipcRaw) == 0 || string(ipcRaw) == "null" {
		ipcRaw = []byte("[]")
	}
	devRaw, _ := json.Marshal(rec.DeviationIDs)
	if len(devRaw) == 0 || string(devRaw) == "null" {
		devRaw = []byte("[]")
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.ebr_step_records (
			id, batch_id, batch_number, sequence_no, step_code, block_type, title, equipment_id,
			ipc_results, ipc_passed, deviation_ids, performer_id, performer_signature_id,
			verifier_id, verifier_signature_id, notes, audit_record_id, executed_at
		) VALUES ($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11::jsonb,$12,$13::uuid,$14,$15::uuid,$16,$17,$18)`,
		rec.ID, rec.BatchID, rec.BatchNumber, rec.Sequence, rec.StepCode, rec.BlockType, rec.Title,
		nullStr(rec.EquipmentID), string(ipcRaw), rec.IPCPassed, string(devRaw), rec.PerformerID,
		rec.PerformerSignatureID, nullStr(rec.VerifierID), nullStr(rec.VerifierSignatureID),
		nullStr(rec.Notes), s.resolveAuditID(ctx, rec.AuditRecordID), rec.ExecutedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("INSERT mes.ebr_step_records: %w", err)
	}
	return nil
}

// SaveDeviation сохраняет или обновляет отклонение и CAPA в mes.deviations.
func (s *Store) SaveDeviation(ctx context.Context, dev ebr.Deviation) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.deviations (
			id, deviation_number, batch_id, batch_number, step_code, severity, status,
			category, description, detected_value, expected_range, opened_by, opened_at,
			capa_justification, resolution_action, resolved_by, resolution_signature_id,
			resolved_at, audit_record_id
		) VALUES ($1::uuid,$2,$3::uuid,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::uuid,$18,$19)
		ON CONFLICT (id) DO UPDATE SET
			status = EXCLUDED.status,
			capa_justification = EXCLUDED.capa_justification,
			resolution_action = EXCLUDED.resolution_action,
			resolved_by = EXCLUDED.resolved_by,
			resolution_signature_id = EXCLUDED.resolution_signature_id,
			resolved_at = EXCLUDED.resolved_at,
			audit_record_id = EXCLUDED.audit_record_id`,
		dev.ID, dev.DeviationNumber, dev.BatchID, dev.BatchNumber, dev.StepCode,
		string(dev.Severity), string(dev.Status), dev.Category, dev.Description,
		nullStr(dev.DetectedValue), nullStr(dev.ExpectedRange), dev.OpenedBy, dev.OpenedAt.UTC(),
		nullStr(dev.CAPAJustification), nullStr(dev.ResolutionAction), nullStr(dev.ResolvedBy),
		nullStr(dev.ResolutionSignatureID), dev.ResolvedAt, s.resolveAuditID(ctx, dev.AuditRecordID),
	)
	if err != nil {
		return fmt.Errorf("UPSERT mes.deviations: %w", err)
	}
	return nil
}

// AppendBatchRelease выполняет append-only вставку решения QA о выпуске серии в mes.batch_releases.
func (s *Store) AppendBatchRelease(ctx context.Context, rel ebr.BatchRelease) error {
	rbeRaw, err := json.Marshal(rel.RBESummary)
	if err != nil {
		return fmt.Errorf("сериализация сводки RBE: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO mes.batch_releases (
			id, batch_id, batch_number, decision, rbe_summary,
			qa_actor_id, qa_signature_id, reason, audit_record_id, released_at
		) VALUES ($1::uuid,$2::uuid,$3,$4,$5::jsonb,$6,$7::uuid,$8,$9,$10)`,
		rel.ID, rel.BatchID, rel.BatchNumber, string(rel.Decision), string(rbeRaw),
		rel.QAActorID, rel.QASignatureID, rel.Reason, s.resolveAuditID(ctx, rel.AuditRecordID),
		rel.ReleasedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("INSERT mes.batch_releases: %w", err)
	}
	return nil
}

// LoadEBRState загружает серии, шаги eBR, отклонения и решения QA о выпуске.
func (s *Store) LoadEBRState(ctx context.Context, recipeSvc *recipes.Service) ([]ebr.BatchOrder, []ebr.StepRecord, []ebr.Deviation, []ebr.BatchRelease, error) {
	bRows, err := s.pool.Query(ctx, `
		SELECT id::text, batch_number, recipe_id::text, recipe_code, recipe_version,
		       product_code, product_name, status, primary_equipment_id, room_id,
		       planned_size_mg, created_by, created_at, started_at, completed_at, released_at, updated_at
		FROM mes.batch_orders ORDER BY created_at ASC`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("SELECT mes.batch_orders: %w", err)
	}
	defer bRows.Close()
	var batches []ebr.BatchOrder
	for bRows.Next() {
		var b ebr.BatchOrder
		var st string
		if err := bRows.Scan(&b.ID, &b.BatchNumber, &b.RecipeID, &b.RecipeCode, &b.RecipeVersion,
			&b.ProductCode, &b.ProductName, &st, &b.PrimaryEquipmentID, &b.RoomID,
			&b.PlannedSizeMg, &b.CreatedBy, &b.CreatedAt, &b.StartedAt, &b.CompletedAt,
			&b.ReleasedAt, &b.UpdatedAt); err != nil {
			return nil, nil, nil, nil, err
		}
		b.Status = ebr.BatchStatus(st)
		b.CreatedAt = b.CreatedAt.UTC()
		b.UpdatedAt = b.UpdatedAt.UTC()
		if recipeSvc != nil {
			if rec, gErr := recipeSvc.Get(ctx, b.RecipeID); gErr == nil {
				for _, blk := range rec.Blocks {
					b.RequiredSteps = append(b.RequiredSteps, blk.Code)
					if blk.Type == recipes.BlockWeighAndDispense {
						b.RequiredDispenseSteps = append(b.RequiredDispenseSteps, blk.Code)
					}
				}
			}
		}
		batches = append(batches, b)
	}
	if err := bRows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}

	sRows, err := s.pool.Query(ctx, `
		SELECT id::text, batch_id::text, batch_number, sequence_no, step_code, block_type, title,
		       COALESCE(equipment_id, ''), ipc_results::text, ipc_passed, deviation_ids::text,
		       performer_id, performer_signature_id::text, COALESCE(verifier_id, ''),
		       COALESCE(verifier_signature_id::text, ''), COALESCE(notes, ''),
		       COALESCE(audit_record_id, 0), executed_at
		FROM mes.ebr_step_records ORDER BY executed_at ASC, sequence_no ASC`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("SELECT mes.ebr_step_records: %w", err)
	}
	defer sRows.Close()
	var steps []ebr.StepRecord
	for sRows.Next() {
		var st ebr.StepRecord
		var ipcRaw, devRaw string
		if err := sRows.Scan(&st.ID, &st.BatchID, &st.BatchNumber, &st.Sequence, &st.StepCode,
			&st.BlockType, &st.Title, &st.EquipmentID, &ipcRaw, &st.IPCPassed, &devRaw,
			&st.PerformerID, &st.PerformerSignatureID, &st.VerifierID, &st.VerifierSignatureID,
			&st.Notes, &st.AuditRecordID, &st.ExecutedAt); err != nil {
			return nil, nil, nil, nil, err
		}
		_ = json.Unmarshal([]byte(ipcRaw), &st.IPCResults)
		_ = json.Unmarshal([]byte(devRaw), &st.DeviationIDs)
		st.ExecutedAt = st.ExecutedAt.UTC()
		steps = append(steps, st)
	}
	if err := sRows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}

	dRows, err := s.pool.Query(ctx, `
		SELECT id::text, deviation_number, batch_id::text, batch_number, step_code, severity, status,
		       category, description, COALESCE(detected_value, ''), COALESCE(expected_range, ''),
		       opened_by, opened_at, COALESCE(capa_justification, ''), COALESCE(resolution_action, ''),
		       COALESCE(resolved_by, ''), COALESCE(resolution_signature_id::text, ''), resolved_at,
		       COALESCE(audit_record_id, 0)
		FROM mes.deviations ORDER BY opened_at ASC`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("SELECT mes.deviations: %w", err)
	}
	defer dRows.Close()
	var devs []ebr.Deviation
	for dRows.Next() {
		var d ebr.Deviation
		var sev, st string
		if err := dRows.Scan(&d.ID, &d.DeviationNumber, &d.BatchID, &d.BatchNumber, &d.StepCode,
			&sev, &st, &d.Category, &d.Description, &d.DetectedValue, &d.ExpectedRange,
			&d.OpenedBy, &d.OpenedAt, &d.CAPAJustification, &d.ResolutionAction, &d.ResolvedBy,
			&d.ResolutionSignatureID, &d.ResolvedAt, &d.AuditRecordID); err != nil {
			return nil, nil, nil, nil, err
		}
		d.Severity = ebr.DeviationSeverity(sev)
		d.Status = ebr.DeviationStatus(st)
		d.OpenedAt = d.OpenedAt.UTC()
		devs = append(devs, d)
	}
	if err := dRows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}

	relRows, err := s.pool.Query(ctx, `
		SELECT id::text, batch_id::text, batch_number, decision, rbe_summary::text,
		       qa_actor_id, qa_signature_id::text, reason, COALESCE(audit_record_id, 0), released_at
		FROM mes.batch_releases ORDER BY released_at ASC`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("SELECT mes.batch_releases: %w", err)
	}
	defer relRows.Close()
	var rels []ebr.BatchRelease
	for relRows.Next() {
		var rel ebr.BatchRelease
		var dec, rbeRaw string
		if err := relRows.Scan(&rel.ID, &rel.BatchID, &rel.BatchNumber, &dec, &rbeRaw,
			&rel.QAActorID, &rel.QASignatureID, &rel.Reason, &rel.AuditRecordID, &rel.ReleasedAt); err != nil {
			return nil, nil, nil, nil, err
		}
		rel.Decision = ebr.BatchStatus(dec)
		_ = json.Unmarshal([]byte(rbeRaw), &rel.RBESummary)
		rel.ReleasedAt = rel.ReleasedAt.UTC()
		rels = append(rels, rel)
	}
	return batches, steps, devs, rels, relRows.Err()
}

// AppendIntegrationEvent выполняет append-only вставку в mes.integration_events.
func (s *Store) AppendIntegrationEvent(ctx context.Context, ev integrations.IntegrationEvent) (int64, error) {
	idem := strings.TrimSpace(ev.IdempotencyKey)
	if idem == "" {
		idem = fallbackUniqueKey("idem")
	}
	corr := strings.TrimSpace(ev.CorrelationID)
	if corr == "" {
		corr = idem
	}
	reqPayload, _ := json.Marshal(map[string]string{
		"operation": ev.Operation,
		"summary":   ev.Summary,
	})
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO mes.integration_events (
			direction, system_name, operation, idempotency_key, correlation_id,
			status, request_payload, error_message, actor_id, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10)
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING id`,
		ev.Direction, ev.System, ev.Operation, idem, corr,
		ev.Status, string(reqPayload), nullStr(ev.ErrorMessage), ev.ActorLogin, ev.CreatedAt.UTC(),
	).Scan(&id)
	if err != nil {
		idem2 := fallbackUniqueKey(idem)
		err2 := s.pool.QueryRow(ctx, `
			INSERT INTO mes.integration_events (
				direction, system_name, operation, idempotency_key, correlation_id,
				status, request_payload, error_message, actor_id, created_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10)
			RETURNING id`,
			ev.Direction, ev.System, ev.Operation, idem2, corr,
			ev.Status, string(reqPayload), nullStr(ev.ErrorMessage), ev.ActorLogin, ev.CreatedAt.UTC(),
		).Scan(&id)
		if err2 != nil {
			return 0, fmt.Errorf("INSERT mes.integration_events: %w", err2)
		}
	}
	return id, nil
}

// SaveSerializationCode сохраняет или обновляет код маркировки GS1 SGTIN в mes.serialization_codes.
func (s *Store) SaveSerializationCode(ctx context.Context, code integrations.SerializationCode) error {
	status := strings.ToUpper(strings.TrimSpace(code.Status))
	switch status {
	case "ORDERED", "UTILIZED", "AGGREGATED", "DROPPED_OUT":
	default:
		status = "ORDERED"
	}
	var level *string
	if lv := strings.ToUpper(strings.TrimSpace(code.ContainerLevel)); lv == "CASE" || lv == "PALLET" {
		level = &lv
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.serialization_codes (
			sgtin, gtin, serial_number, batch_number, status, parent_sscc, container_level, dropout_reason, issued_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (sgtin) DO UPDATE SET
			status = EXCLUDED.status,
			parent_sscc = EXCLUDED.parent_sscc,
			container_level = EXCLUDED.container_level,
			dropout_reason = EXCLUDED.dropout_reason,
			updated_at = NOW()`,
		code.SGTIN, code.GTIN, code.SerialNumber, code.BatchNumber, status,
		nullStr(code.ParentSSCC), level, nullStr(code.DropoutReason), code.IssuedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("UPSERT mes.serialization_codes: %w", err)
	}
	return nil
}

// LoadIntegrationEvents загружает журнал интеграционных событий из mes.integration_events.
func (s *Store) LoadIntegrationEvents(ctx context.Context) ([]integrations.IntegrationEvent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, direction, system_name, operation, idempotency_key, correlation_id,
		       status, COALESCE(request_payload->>'summary', ''), COALESCE(error_message, ''),
		       actor_id, created_at
		FROM mes.integration_events ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("SELECT mes.integration_events: %w", err)
	}
	defer rows.Close()
	var out []integrations.IntegrationEvent
	for rows.Next() {
		var ev integrations.IntegrationEvent
		if err := rows.Scan(&ev.ID, &ev.Direction, &ev.System, &ev.Operation, &ev.IdempotencyKey,
			&ev.CorrelationID, &ev.Status, &ev.Summary, &ev.ErrorMessage, &ev.ActorLogin, &ev.CreatedAt); err != nil {
			return nil, err
		}
		ev.CreatedAt = ev.CreatedAt.UTC()
		out = append(out, ev)
	}
	return out, rows.Err()
}

// AppendGMPReport выполняет append-only вставку подписанного отчёта в mes.gmp_reports.
func (s *Store) AppendGMPReport(ctx context.Context, rec reports.GMPReportRecord) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mes.gmp_reports (
			id, report_type, batch_id, batch_number, payload_json, payload_sha256,
			signature_b64, crypto_algorithm, crypto_key_version, generated_by,
			audit_record_id, generated_at
		) VALUES ($1::uuid,$2,$3::uuid,$4,$5::jsonb,$6,$7,$8,$9,$10,$11,$12)`,
		rec.ID, rec.ReportType, nullStr(rec.BatchID), nullStr(rec.BatchNumber),
		string(rec.PayloadJSON), rec.PayloadSHA256, rec.SignatureB64, rec.CryptoAlgorithm,
		rec.CryptoKeyVersion, rec.GeneratedBy, s.resolveAuditID(ctx, rec.AuditRecordID),
		rec.GeneratedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("INSERT mes.gmp_reports: %w", err)
	}
	return nil
}

// LoadBatchDossiers загружает архивные досье серий (BATCH_DOSSIER) из mes.gmp_reports.
func (s *Store) LoadBatchDossiers(ctx context.Context) ([]reports.BatchDossier, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, report_type, COALESCE(batch_id::text, ''), COALESCE(batch_number, ''),
		       payload_json::text, payload_sha256, signature_b64, crypto_algorithm,
		       crypto_key_version, generated_by, COALESCE(audit_record_id, 0), generated_at
		FROM mes.gmp_reports
		WHERE report_type = 'BATCH_DOSSIER'
		ORDER BY generated_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("SELECT mes.gmp_reports: %w", err)
	}
	defer rows.Close()
	var out []reports.BatchDossier
	for rows.Next() {
		var d reports.BatchDossier
		var payloadRaw string
		if err := rows.Scan(&d.ID, &d.ReportType, &d.BatchID, &d.BatchNumber, &payloadRaw,
			&d.PayloadSHA256, &d.SignatureB64, &d.CryptoAlgorithm, &d.CryptoKeyVersion,
			&d.GeneratedBy, &d.AuditRecordID, &d.GeneratedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(payloadRaw), &d.Payload)
		d.GeneratedAt = d.GeneratedAt.UTC()
		out = append(out, d)
	}
	return out, rows.Err()
}
