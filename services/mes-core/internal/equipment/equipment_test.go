package equipment

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
)

func setupEquipmentTest(t *testing.T, baseTime time.Time) (*Service, *esign.Service, *audit.Service) {
	t.Helper()
	prov, err := crypto.NewEphemeralEd25519Provider("v1")
	if err != nil {
		t.Fatal(err)
	}
	auditSvc, err := audit.NewService(audit.NewMemoryRepository(), prov, audit.NoopAnchorSink{})
	if err != nil {
		t.Fatal(err)
	}
	esignSvc, err := esign.NewService(prov, auditSvc, nil, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	eqSvc, err := NewService(auditSvc, esignSvc)
	if err != nil {
		t.Fatal(err)
	}
	eqSvc.SetClock(func() time.Time { return baseTime })
	return eqSvc, esignSvc, auditSvc
}

func testPrincipal(id, login, fullName string, role auth.Role) auth.Principal {
	return auth.Principal{
		ID:         id,
		Login:      login,
		FullName:   fullName,
		Roles:      []auth.Role{role},
		AuthTime:   time.Now().UTC(),
		TerminalID: "TERM-WC01",
		ClientIP:   "10.0.1.15",
	}
}

func signFourEyesLC(t *testing.T, esignSvc *esign.Service, op, sup auth.Principal, eqID, batch string) (string, string) {
	t.Helper()
	ctx := context.Background()
	pSig, err := esignSvc.Sign(ctx, op, esign.SignRequest{
		EntityType:      "line_clearance",
		EntityID:        eqID + ":" + batch,
		Meaning:         esign.MeaningPerformedBy,
		Reason:          "Выполнена очистка линии перед серией " + batch,
		Payload:         "eq=" + eqID + ";batch=" + batch,
		ReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	vSig, err := esignSvc.Cosign(ctx, sup, esign.CosignRequest{
		ParentSignatureID: pSig.ID,
		Meaning:           esign.MeaningVerifiedBy,
		Reason:            "Подтверждена чистота линии перед серией " + batch,
		ReAuthConfirmed:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return pSig.ID, vSig.ID
}

// TestOQ11_CHT_DHT_AndCalibrationFailClosed проверяет требования GAMP 5 OQ-11:
// истечение CHT, DHT или срока поверки автоматически блокирует допуск оборудования к серии (Fail-Closed).
func TestOQ11_CHT_DHT_AndCalibrationFailClosed(t *testing.T) {
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	svc, esignSvc, _ := setupEquipmentTest(t, base)
	ctx := context.Background()

	metro := testPrincipal("guid-met-1", "kuznetsov.met", "Кузнецов А.П.", auth.RoleMetrologist)
	op := testPrincipal("guid-op-1", "ivanov.op", "Иванов И.И.", auth.RoleOperator)
	sup := testPrincipal("guid-sup-1", "smirnova.sup", "Смирнова Е.В.", auth.RoleSupervisor)

	cht := base.Add(4 * time.Hour)
	calDue := base.Add(48 * time.Hour)
	lastCal := base.Add(-10 * 24 * time.Hour)

	if _, err := svc.CreateRoom(ctx, metro, CreateRoomRequest{
		ID: "WC-01", SiteCode: "SITE-01", AreaCode: "DISP", Code: "WC-01", Name: "Весовая кабина 1", CleanClass: "D", CleanHoldUntil: &cht,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateEquipment(ctx, metro, CreateEquipmentRequest{
		ID: "SC-01", RoomID: "WC-01", Code: "SC-01", Name: "Весы Sartorius Cubis II", Kind: "SCALE",
		CleanHoldUntil: &cht, LastCalibrationAt: &lastCal, CalibrationDueAt: &calDue,
	}); err != nil {
		t.Fatal(err)
	}

	pSigID, vSigID := signFourEyesLC(t, esignSvc, op, sup, "SC-01", "B2026-100")
	if _, err := svc.RecordLineClearance(ctx, op, "SC-01", LineClearanceRequest{
		BatchNumber:          "B2026-100",
		Checklist:            []ChecklistItem{{Code: "LC-01", Description: "Отсутствие остатков предыдущей серии", Checked: true}},
		PerformerSignatureID: pSigID,
		VerifierSignatureID:  vSigID,
		ValidHours:           72,
	}); err != nil {
		t.Fatal(err)
	}

	res, err := svc.ValidateReadyForBatch(ctx, "SC-01", "B2026-100", base.Add(2*time.Hour))
	if err != nil || !res.Ready {
		t.Fatalf("ожидался допуск оборудования, получено ready=%v err=%v", res.Ready, err)
	}

	resCHT, err := svc.ValidateReadyForBatch(ctx, "SC-01", "B2026-100", base.Add(5*time.Hour))
	if !errors.Is(err, ErrNotReadyForBatch) || resCHT.Ready {
		t.Fatalf("ожидалась блокировка при истечении CHT, получено ready=%v err=%v", resCHT.Ready, err)
	}

	expiredDHT := base.Add(-1 * time.Hour)
	longCHT := base.Add(100 * time.Hour)
	if _, err := svc.ChangeStatus(ctx, metro, "SC-01", StatusChangeRequest{
		Status: StatusClean, CleanHoldUntil: &longCHT, DirtyHoldUntil: &expiredDHT, Reason: "Проверка контроля DHT",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ValidateReadyForBatch(ctx, "SC-01", "B2026-100", base); !errors.Is(err, ErrNotReadyForBatch) {
		t.Fatalf("ожидалась блокировка при истечении DHT, получено: %v", err)
	}

	expiredCal := base.Add(-1 * time.Minute)
	validDHT := base.Add(100 * time.Hour)
	if _, err := svc.ChangeStatus(ctx, metro, "SC-01", StatusChangeRequest{
		Status: StatusClean, CleanHoldUntil: &longCHT, DirtyHoldUntil: &validDHT, CalibrationDueAt: &expiredCal, Reason: "Имитация истечения срока поверки",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ValidateReadyForBatch(ctx, "SC-01", "B2026-100", base); !errors.Is(err, ErrNotReadyForBatch) {
		t.Fatalf("ожидалась блокировка при просроченной поверке, получено: %v", err)
	}
}

// TestOQ12_HardGatedLineClearance проверяет требования GAMP 5 OQ-12:
// Hard-Gated Line Clearance требует полный чек-лист, правило «четыре глаза» и привязку к конкретной серии.
func TestOQ12_HardGatedLineClearance(t *testing.T) {
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	svc, esignSvc, _ := setupEquipmentTest(t, base)
	ctx := context.Background()

	metro := testPrincipal("guid-met-1", "kuznetsov.met", "Кузнецов А.П.", auth.RoleMetrologist)
	op := testPrincipal("guid-op-1", "ivanov.op", "Иванов И.И.", auth.RoleOperator)
	sup := testPrincipal("guid-sup-1", "smirnova.sup", "Смирнова Е.В.", auth.RoleSupervisor)

	cht := base.Add(24 * time.Hour)
	calDue := base.Add(180 * 24 * time.Hour)
	_, _ = svc.CreateRoom(ctx, metro, CreateRoomRequest{ID: "WC-01", SiteCode: "S1", AreaCode: "A1", Code: "WC-01", Name: "Кабина 1", CleanClass: "D", CleanHoldUntil: &cht})
	_, _ = svc.CreateEquipment(ctx, metro, CreateEquipmentRequest{ID: "SC-01", RoomID: "WC-01", Code: "SC-01", Name: "Весы 1", Kind: "SCALE", CleanHoldUntil: &cht, CalibrationDueAt: &calDue})

	if _, err := svc.ValidateReadyForBatch(ctx, "SC-01", "B2026-200", base); !errors.Is(err, ErrNotReadyForBatch) {
		t.Fatalf("ожидалась блокировка без Line Clearance, получено: %v", err)
	}

	pSigID, vSigID := signFourEyesLC(t, esignSvc, op, sup, "SC-01", "B2026-200")

	_, err := svc.RecordLineClearance(ctx, op, "SC-01", LineClearanceRequest{
		BatchNumber: "B2026-200",
		Checklist: []ChecklistItem{
			{Code: "LC-01", Description: "Убраны этикетки предыдущей серии", Checked: true},
			{Code: "LC-02", Description: "Проверена чистота платформы весов", Checked: false},
		},
		PerformerSignatureID: pSigID,
		VerifierSignatureID:  vSigID,
	})
	if !errors.Is(err, ErrLineClearanceIncomplete) {
		t.Fatalf("ожидалась ошибка ErrLineClearanceIncomplete, получено: %v", err)
	}

	_, err = svc.RecordLineClearance(ctx, op, "SC-01", LineClearanceRequest{
		BatchNumber:          "B2026-200",
		Checklist:            []ChecklistItem{{Code: "LC-01", Description: "Проверка выполнена", Checked: true}},
		PerformerSignatureID: pSigID,
		VerifierSignatureID:  pSigID,
	})
	if !errors.Is(err, ErrLineClearanceFourEyes) {
		t.Fatalf("ожидалась ошибка ErrLineClearanceFourEyes, получено: %v", err)
	}

	if _, err := svc.RecordLineClearance(ctx, op, "SC-01", LineClearanceRequest{
		BatchNumber:          "B2026-200",
		Checklist:            []ChecklistItem{{Code: "LC-01", Description: "Проверка выполнена", Checked: true}},
		PerformerSignatureID: pSigID,
		VerifierSignatureID:  vSigID,
	}); err != nil {
		t.Fatal(err)
	}
	if res, err := svc.ValidateReadyForBatch(ctx, "SC-01", "B2026-200", base); err != nil || !res.Ready {
		t.Fatalf("ожидался допуск для серии B2026-200, получено ready=%v err=%v", res.Ready, err)
	}
	if _, err := svc.ValidateReadyForBatch(ctx, "SC-01", "B2026-201", base); !errors.Is(err, ErrNotReadyForBatch) {
		t.Fatalf("ожидалась блокировка для другой серии B2026-201, получено: %v", err)
	}
}

// TestOQ13_CalibrationOOTImpactWindow проверяет требования GAMP 5 OQ-13:
// Calibration OOT переводит оборудование в OUT_OF_SERVICE и точно определяет окно воздействия на серии.
func TestOQ13_CalibrationOOTImpactWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	svc, _, auditSvc := setupEquipmentTest(t, t0)
	ctx := context.Background()

	metro := testPrincipal("guid-met-1", "kuznetsov.met", "Кузнецов А.П.", auth.RoleMetrologist)
	op := testPrincipal("guid-op-1", "ivanov.op", "Иванов И.И.", auth.RoleOperator)

	lastCal := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	calDue := time.Date(2027, 6, 10, 9, 0, 0, 0, time.UTC)

	_, _ = svc.CreateRoom(ctx, metro, CreateRoomRequest{ID: "WC-01", SiteCode: "S1", AreaCode: "A1", Code: "WC-01", Name: "Кабина 1", CleanClass: "D"})
	_, _ = svc.CreateEquipment(ctx, metro, CreateEquipmentRequest{
		ID: "SC-01", RoomID: "WC-01", Code: "SC-01", Name: "Весы 1", Kind: "SCALE",
		LastCalibrationAt: &lastCal, CalibrationDueAt: &calDue,
	})

	svc.SetClock(func() time.Time { return time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC) })
	if _, err := svc.RecordBatchUsage(ctx, op, "SC-01", "B2026-001-BEFORE", "Навеска до поверки"); err != nil {
		t.Fatal(err)
	}

	svc.SetClock(func() time.Time { return time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC) })
	if _, err := svc.RecordBatchUsage(ctx, op, "SC-01", "B2026-002-IMPACTED", "Навеска АФС"); err != nil {
		t.Fatal(err)
	}
	svc.SetClock(func() time.Time { return time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC) })
	if _, err := svc.RecordBatchUsage(ctx, op, "SC-01", "B2026-003-IMPACTED", "Навеска вспомогательного вещества"); err != nil {
		t.Fatal(err)
	}

	detectedAt := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return detectedAt })
	report, err := svc.ReportCalibrationOOT(ctx, metro, "SC-01", detectedAt, lastCal, "Отклонение контрольной гири 500 г на +0.8 г")
	if err != nil {
		t.Fatal(err)
	}

	eq, err := svc.GetEquipment(ctx, "SC-01")
	if err != nil {
		t.Fatal(err)
	}
	if eq.Status != StatusOutOfService {
		t.Fatalf("ожидался статус OUT_OF_SERVICE, получен %s", eq.Status)
	}
	if len(report.AffectedBatches) != 2 || report.AffectedBatches[0] != "B2026-002-IMPACTED" || report.AffectedBatches[1] != "B2026-003-IMPACTED" {
		t.Fatalf("некорректный перечень затронутых серий OOT: %+v", report.AffectedBatches)
	}

	verify, err := auditSvc.VerifyChain(ctx)
	if err != nil || !verify.Valid {
		t.Fatalf("нарушена целостность audit_trail: %+v err=%v", verify, err)
	}
}
