package ebr

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/weighdispense"
)

type ebrFixture struct {
	now         time.Time
	audit       *audit.Service
	esign       *esign.Service
	eq          *equipment.Service
	rec         *recipes.Service
	inv         *inventory.Service
	sim         *weighdispense.SimulatedDeviceClient
	wd          *weighdispense.Service
	svc         *Service
	op          auth.Principal
	sup         auth.Principal
	qa          auth.Principal
	metro       auth.Principal
	admin       auth.Principal
	draftRecID  string
	approvedID  string
	huID        string
	equipmentID string
}

func newEBRFixture(t *testing.T) *ebrFixture {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	prov, err := crypto.NewEphemeralEd25519Provider("v1")
	if err != nil {
		t.Fatalf("NewEphemeralEd25519Provider: %v", err)
	}
	auditSvc, err := audit.NewService(audit.NewMemoryRepository(), prov, nil)
	if err != nil {
		t.Fatalf("audit.NewService: %v", err)
	}
	esignSvc, err := esign.NewService(prov, auditSvc, nil, 5*time.Minute)
	if err != nil {
		t.Fatalf("esign.NewService: %v", err)
	}
	eqSvc, err := equipment.NewService(auditSvc, esignSvc)
	if err != nil {
		t.Fatalf("equipment.NewService: %v", err)
	}
	eqSvc.SetClock(func() time.Time { return now })

	recSvc, err := recipes.NewService(auditSvc, esignSvc)
	if err != nil {
		t.Fatalf("recipes.NewService: %v", err)
	}
	invSvc, err := inventory.NewService(auditSvc, esignSvc)
	if err != nil {
		t.Fatalf("inventory.NewService: %v", err)
	}
	invSvc.SetClock(func() time.Time { return now })

	sim := weighdispense.NewSimulatedDeviceClient()
	wdSvc, err := weighdispense.NewService(auditSvc, esignSvc, eqSvc, recSvc, invSvc, sim, sim)
	if err != nil {
		t.Fatalf("weighdispense.NewService: %v", err)
	}
	wdSvc.SetClock(func() time.Time { return now })

	ebrSvc, err := NewService(auditSvc, esignSvc, eqSvc, recSvc, wdSvc)
	if err != nil {
		t.Fatalf("ebr.NewService: %v", err)
	}
	ebrSvc.SetClock(func() time.Time { return now })

	op := auth.Principal{ID: "op-1", Login: "ivanov.op", FullName: "Иванов И.И.", Roles: []auth.Role{auth.RoleOperator}, AuthTime: now, TerminalID: "TERM-1", ClientIP: "127.0.0.1"}
	sup := auth.Principal{ID: "sup-1", Login: "smirnova.sup", FullName: "Смирнова Е.В.", Roles: []auth.Role{auth.RoleSupervisor}, AuthTime: now, TerminalID: "TERM-1", ClientIP: "127.0.0.1"}
	qa := auth.Principal{ID: "qa-1", Login: "kuznetsov.qa", FullName: "Кузнецов Д.С.", Roles: []auth.Role{auth.RoleQA}, AuthTime: now, TerminalID: "TERM-QA", ClientIP: "127.0.0.1"}
	metro := auth.Principal{ID: "met-1", Login: "volkov.met", FullName: "Волков И.Н.", Roles: []auth.Role{auth.RoleMetrologist}, AuthTime: now, TerminalID: "TERM-MET", ClientIP: "127.0.0.1"}
	admin := auth.Principal{ID: "adm-1", Login: "petrov.adm", FullName: "Петров А.В.", Roles: []auth.Role{auth.RoleAdmin}, AuthTime: now, TerminalID: "TERM-ADM", ClientIP: "127.0.0.1"}

	cht := now.Add(24 * time.Hour)
	lastCal := now.Add(-10 * 24 * time.Hour)
	calDue := now.Add(180 * 24 * time.Hour)

	if _, err := eqSvc.CreateRoom(ctx, metro, equipment.CreateRoomRequest{
		ID: "WC-01", SiteCode: "SITE-1", AreaCode: "DISP", Code: "WC-01",
		Name: "Весовая кабина №1", CleanClass: "D", Status: equipment.StatusClean, CleanHoldUntil: &cht,
	}); err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	if _, err := eqSvc.CreateEquipment(ctx, metro, equipment.CreateEquipmentRequest{
		ID: "SC-01", RoomID: "WC-01", Code: "SC-01", Name: "Весы Sartorius Cubis II",
		Kind: "SCALE", Status: equipment.StatusClean, CleanHoldUntil: &cht,
		LastCalibrationAt: &lastCal, CalibrationDueAt: &calDue,
	}); err != nil {
		t.Fatalf("CreateEquipment: %v", err)
	}

	blocks := []recipes.BuildingBlock{
		{
			Sequence: 1, Code: "WD-01", Type: recipes.BlockWeighAndDispense,
			Title: "Дозирование МКЦ-102", MaterialCode: "MAT-MCC-102",
			Tolerance: recipes.ToleranceSpec{NominalMg: 50000, TolerancePct: 2.0, DisplayUnit: "g"},
		},
		{
			Sequence: 2, Code: "IPC-01", Type: recipes.BlockInProcessControl,
			Title:     "Контроль средней массы таблетки (IPC)",
			Tolerance: recipes.ToleranceSpec{NominalMg: 500, DisplayUnit: "mg"},
			Parameters: map[string]string{
				"ipc_name":     "Средняя масса таблетки",
				"ipc_min":      "485",
				"ipc_max":      "515",
				"ipc_severity": "MAJOR",
			},
		},
	}

	draft, err := recSvc.Create(ctx, sup, recipes.CreateRecipeRequest{
		Code: "MBR-DRAFT", ProductCode: "PROD-1", ProductName: "Черновик", DosageForm: "Таблетки",
		VersionMajor: 1, VersionMinor: 0, Blocks: blocks,
	})
	if err != nil {
		t.Fatalf("Create draft MBR: %v", err)
	}
	approved, err := recSvc.Create(ctx, sup, recipes.CreateRecipeRequest{
		Code: "MBR-PROD", ProductCode: "PROD-1", ProductName: "Парацетамол 500 мг", DosageForm: "Таблетки",
		VersionMajor: 1, VersionMinor: 0, Blocks: blocks,
	})
	if err != nil {
		t.Fatalf("Create prod MBR: %v", err)
	}
	if _, err := recSvc.SubmitForReview(ctx, sup, approved.ID, "На утверждение QA"); err != nil {
		t.Fatalf("SubmitForReview: %v", err)
	}
	if _, err := recSvc.Approve(ctx, qa, approved.ID, recipes.ApproveRequest{Reason: "Утверждено QA", ReAuthConfirmed: true}); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	lot, err := invSvc.CreateLot(ctx, sup, inventory.CreateLotRequest{
		MaterialCode: "MAT-MCC-102", MaterialName: "МКЦ-102", SupplierLot: "SUP-1", InternalLot: "LOT-MCC-1",
		CoA:            inventory.CoA{Number: "COA-1", AssayPercent: 100, MoisturePercent: 0, PotencyBasis: "AS_IS"},
		ManufacturedAt: now.Add(-20 * 24 * time.Hour), ExpiryDate: now.Add(365 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateLot: %v", err)
	}
	if _, err := invSvc.ChangeQualityStatus(ctx, qa, lot.ID, inventory.ChangeQualityStatusRequest{
		Status: inventory.StatusApproved, Reason: "Одобрено QA", ReAuthConfirmed: true,
	}); err != nil {
		t.Fatalf("Approve lot: %v", err)
	}
	hu, err := invSvc.CreateHU(ctx, sup, inventory.CreateHURequest{
		HUCode: "HU-MCC-01", LotID: lot.ID, QuantityMg: 250000, StorageZone: "DISP-1",
	})
	if err != nil {
		t.Fatalf("CreateHU: %v", err)
	}

	return &ebrFixture{
		now: now, audit: auditSvc, esign: esignSvc, eq: eqSvc, rec: recSvc, inv: invSvc,
		sim: sim, wd: wdSvc, svc: ebrSvc, op: op, sup: sup, qa: qa, metro: metro, admin: admin,
		draftRecID: draft.ID, approvedID: approved.ID, huID: hu.ID, equipmentID: "SC-01",
	}
}

func (f *ebrFixture) passLineClearance(t *testing.T, batchNumber string) {
	t.Helper()
	ctx := context.Background()
	pSig, err := f.esign.Sign(ctx, f.op, esign.SignRequest{
		EntityType: "line_clearance", EntityID: "SC-01:" + batchNumber,
		Meaning: esign.MeaningPerformedBy, Reason: "Line Clearance",
		Payload: "lc:" + batchNumber, ReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatalf("LC sign: %v", err)
	}
	vSig, err := f.esign.Cosign(ctx, f.sup, esign.CosignRequest{
		ParentSignatureID: pSig.ID, Meaning: esign.MeaningVerifiedBy,
		Reason: "Контроль LC", ReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatalf("LC cosign: %v", err)
	}
	if _, err := f.eq.RecordLineClearance(ctx, f.op, "SC-01", equipment.LineClearanceRequest{
		BatchNumber: batchNumber,
		Checklist: []equipment.ChecklistItem{
			{Code: "LC-1", Description: "Отсутствие остатков предыдущей серии", Checked: true},
		},
		PerformerSignatureID: pSig.ID,
		VerifierSignatureID:  vSig.ID,
		ValidHours:           8,
	}); err != nil {
		t.Fatalf("RecordLineClearance: %v", err)
	}
}

// OQ-18: создание серии строго из APPROVED MBR и Fail-Closed блокировка запуска без Line Clearance / готовности оборудования.
func TestOQ18_ApprovedMBRAndFailClosedStart(t *testing.T) {
	ctx := context.Background()
	f := newEBRFixture(t)

	// 1. Создание серии из DRAFT MBR должно отклоняться.
	if _, err := f.svc.CreateBatchOrder(ctx, f.op, CreateBatchRequest{
		BatchNumber: "BATCH-DRAFT-1", RecipeID: f.draftRecID, PrimaryEquipmentID: "SC-01", PlannedSizeMg: 50000,
	}); !errors.Is(err, ErrRecipeNotApproved) {
		t.Fatalf("ожидалась ошибка ErrRecipeNotApproved для DRAFT MBR, получено: %v", err)
	}

	// 2. Администратор не имеет прав на производственное исполнение (Segregation of Duties).
	if _, err := f.svc.CreateBatchOrder(ctx, f.admin, CreateBatchRequest{
		BatchNumber: "BATCH-ADM-1", RecipeID: f.approvedID, PrimaryEquipmentID: "SC-01", PlannedSizeMg: 50000,
	}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("ожидался отказ auth.ErrForbidden для роли admin, получено: %v", err)
	}

	// 3. Создание серии из APPROVED MBR проходит успешно.
	batch, err := f.svc.CreateBatchOrder(ctx, f.op, CreateBatchRequest{
		BatchNumber: "BATCH-OQ18", RecipeID: f.approvedID, PrimaryEquipmentID: "SC-01", PlannedSizeMg: 50000,
	})
	if err != nil || batch.Status != BatchPlanned {
		t.Fatalf("ожидалась серия PLANNED, получено: %+v, err=%v", batch, err)
	}

	// 4. Запуск без Line Clearance блокируется (Fail-Closed).
	if _, err := f.svc.StartBatch(ctx, f.op, batch.ID, StartBatchRequest{}); !errors.Is(err, equipment.ErrNotReadyForBatch) {
		t.Fatalf("ожидалась блокировка ErrNotReadyForBatch без Line Clearance, получено: %v", err)
	}

	// 5. После прохождения Line Clearance запуск серии успешен.
	f.passLineClearance(t, batch.BatchNumber)
	started, err := f.svc.StartBatch(ctx, f.op, batch.ID, StartBatchRequest{Note: "Запуск серии OQ-18"})
	if err != nil || started.Status != BatchInProgress {
		t.Fatalf("ожидался статус IN_PROGRESS, получено: %+v, err=%v", started, err)
	}
}

// OQ-19: выполнение шагов eBR, контроль IPC, автоматическая регистрация Deviation при OOS и закрытие ролью QA с ЭП.
func TestOQ19_StepExecutionIPCDeviationAndQAResolution(t *testing.T) {
	ctx := context.Background()
	f := newEBRFixture(t)

	batch, err := f.svc.CreateBatchOrder(ctx, f.op, CreateBatchRequest{
		BatchNumber: "BATCH-OQ19", RecipeID: f.approvedID, PrimaryEquipmentID: "SC-01", PlannedSizeMg: 50000,
	})
	if err != nil {
		t.Fatalf("CreateBatchOrder: %v", err)
	}
	f.passLineClearance(t, batch.BatchNumber)
	if _, err := f.svc.StartBatch(ctx, f.op, batch.ID, StartBatchRequest{}); err != nil {
		t.Fatalf("StartBatch: %v", err)
	}

	// Попытка перепрыгнуть на IPC-01 до WD-01 блокируется.
	if _, _, err := f.svc.ExecuteStep(ctx, f.op, batch.ID, ExecuteStepRequest{
		StepCode: "IPC-01", ReAuthConfirmed: true,
	}); !errors.Is(err, ErrStepOutOfOrder) {
		t.Fatalf("ожидалась ошибка ErrStepOutOfOrder, получено: %v", err)
	}

	// Закрытие шага WD-01 без выполненной навески блокируется.
	if _, _, err := f.svc.ExecuteStep(ctx, f.op, batch.ID, ExecuteStepRequest{
		StepCode: "WD-01", ReAuthConfirmed: true,
	}); !errors.Is(err, ErrDispenseRequired) {
		t.Fatalf("ожидалась ошибка ErrDispenseRequired, получено: %v", err)
	}

	// Выполняем навеску и закрываем шаг WD-01.
	f.sim.SetReading("SC-01", weighdispense.ScaleReading{Stable: true, NetMg: 50100, TareMg: 300, Unit: "g"})
	if _, err := f.wd.Dispense(ctx, f.op, weighdispense.DispenseRequest{
		BatchID: batch.ID, BatchNumber: batch.BatchNumber, RecipeID: f.approvedID,
		StepCode: "WD-01", HUID: f.huID, ScaleID: "SC-01", ReAuthConfirmed: true,
	}); err != nil {
		t.Fatalf("Dispense: %v", err)
	}
	if _, _, err := f.svc.ExecuteStep(ctx, f.op, batch.ID, ExecuteStepRequest{
		StepCode: "WD-01", ReAuthConfirmed: true, Reason: "Подтверждение навески WD-01",
	}); err != nil {
		t.Fatalf("ExecuteStep WD-01: %v", err)
	}

	// Выполняем шаг IPC-01 с выходом за пределы допуска (530 мг > 515 мг) -> автогенерация MAJOR Deviation.
	oosVal := 530.0
	stepRec, devs, err := f.svc.ExecuteStep(ctx, f.op, batch.ID, ExecuteStepRequest{
		StepCode: "IPC-01",
		IPCInputs: []IPCInput{
			{Name: "Средняя масса таблетки", NumericValue: &oosVal, Unit: "mg"},
		},
		ReAuthConfirmed: true,
		Reason:          "Фиксация результата IPC",
	})
	if err != nil {
		t.Fatalf("ExecuteStep IPC-01: %v", err)
	}
	if stepRec.IPCPassed || len(devs) != 1 || devs[0].Severity != SeverityMajor || devs[0].Status != DeviationOpen {
		t.Fatalf("ожидалось открытое MAJOR отклонение по IPC OOS, получено: step=%+v devs=%+v", stepRec, devs)
	}

	// Оператор не может закрыть отклонение (требуется роль QA).
	if _, err := f.svc.ResolveDeviation(ctx, f.op, devs[0].ID, ResolveDeviationRequest{
		CAPAJustification: "Попытка оператора", ResolutionAction: "Корректировка", ReAuthConfirmed: true,
	}); !errors.Is(err, ErrQARoleRequired) {
		t.Fatalf("ожидался отказ ErrQARoleRequired для оператора, получено: %v", err)
	}

	// QA закрывает отклонение с CAPA и ЭП 21 CFR Part 11.
	closed, err := f.svc.ResolveDeviation(ctx, f.qa, devs[0].ID, ResolveDeviationRequest{
		CAPAJustification: "Проведено расследование CAPA-2026-19: переналадка таблетпресса, партия соответствует спецификации после отбраковки пробы",
		ResolutionAction:  "Утверждена переналадка и дополнительный отбор проб",
		ReAuthConfirmed:   true,
	})
	if err != nil || closed.Status != DeviationClosed || closed.ResolutionSignatureID == "" {
		t.Fatalf("ожидалось закрытие отклонения с ЭП QA, получено: %+v, err=%v", closed, err)
	}
}

// OQ-20: Review by Exception (RBE) и выпуск серии QA (блокировка при открытых MAJOR/CRITICAL, выпуск после закрытия).
func TestOQ20_RBEAndQABatchRelease(t *testing.T) {
	ctx := context.Background()
	f := newEBRFixture(t)

	batch, err := f.svc.CreateBatchOrder(ctx, f.op, CreateBatchRequest{
		BatchNumber: "BATCH-OQ20", RecipeID: f.approvedID, PrimaryEquipmentID: "SC-01", PlannedSizeMg: 50000,
	})
	if err != nil {
		t.Fatalf("CreateBatchOrder: %v", err)
	}
	f.passLineClearance(t, batch.BatchNumber)
	if _, err := f.svc.StartBatch(ctx, f.op, batch.ID, StartBatchRequest{}); err != nil {
		t.Fatalf("StartBatch: %v", err)
	}

	// Выполняем навеску и оба шага, причём на IPC-01 возникает MAJOR отклонение.
	f.sim.SetReading("SC-01", weighdispense.ScaleReading{Stable: true, NetMg: 50000, TareMg: 200, Unit: "g"})
	if _, err := f.wd.Dispense(ctx, f.op, weighdispense.DispenseRequest{
		BatchID: batch.ID, BatchNumber: batch.BatchNumber, RecipeID: f.approvedID,
		StepCode: "WD-01", HUID: f.huID, ScaleID: "SC-01", ReAuthConfirmed: true,
	}); err != nil {
		t.Fatalf("Dispense: %v", err)
	}
	if _, _, err := f.svc.ExecuteStep(ctx, f.op, batch.ID, ExecuteStepRequest{
		StepCode: "WD-01", ReAuthConfirmed: true,
	}); err != nil {
		t.Fatalf("ExecuteStep WD-01: %v", err)
	}
	oosVal := 470.0
	_, devs, err := f.svc.ExecuteStep(ctx, f.op, batch.ID, ExecuteStepRequest{
		StepCode: "IPC-01",
		IPCInputs: []IPCInput{
			{Name: "Средняя масса таблетки", NumericValue: &oosVal, Unit: "mg"},
		},
		ReAuthConfirmed: true,
	})
	if err != nil || len(devs) != 1 {
		t.Fatalf("ExecuteStep IPC-01: err=%v, devs=%d", err, len(devs))
	}

	// 1. RBE должен сигнализировать ReadyForRelease=false из-за открытого MAJOR отклонения.
	rbeBefore, err := f.svc.GetRBEReport(ctx, batch.ID)
	if err != nil {
		t.Fatalf("GetRBEReport: %v", err)
	}
	if rbeBefore.ReadyForRelease || rbeBefore.OpenBlockingDeviations != 1 || rbeBefore.BatchStatus != BatchPendingQARelease {
		t.Fatalf("некорректный RBE до закрытия отклонения: %+v", rbeBefore)
	}

	// 2. Выпуск серии QA блокируется при открытом MAJOR отклонении.
	if _, err := f.svc.ReleaseBatch(ctx, f.qa, batch.ID, ReleaseBatchRequest{
		Reason: "Попытка досрочного выпуска", ReAuthConfirmed: true,
	}); !errors.Is(err, ErrReleaseBlocked) {
		t.Fatalf("ожидалась блокировка ErrReleaseBlocked, получено: %v", err)
	}

	// 3. Администратор и супервизор не могут выпускать серии (только QA).
	if _, err := f.svc.ReleaseBatch(ctx, f.admin, batch.ID, ReleaseBatchRequest{
		Reason: "Попытка admin", ReAuthConfirmed: true,
	}); !errors.Is(err, ErrQARoleRequired) {
		t.Fatalf("ожидался отказ ErrQARoleRequired для admin, получено: %v", err)
	}

	// 4. QA закрывает отклонение -> RBE становится ReadyForRelease=true -> выпуск серии с ЭП RELEASED_BY успешен.
	if _, err := f.svc.ResolveDeviation(ctx, f.qa, devs[0].ID, ResolveDeviationRequest{
		CAPAJustification: "Проведена оценка влияния на качество, критических рисков нет (CAPA-2026-20)",
		ResolutionAction:  "Подтверждено соответствие спецификации по повторным пробам",
		ReAuthConfirmed:   true,
	}); err != nil {
		t.Fatalf("ResolveDeviation: %v", err)
	}

	rbeAfter, err := f.svc.GetRBEReport(ctx, batch.ID)
	if err != nil || !rbeAfter.ReadyForRelease || rbeAfter.OpenBlockingDeviations != 0 {
		t.Fatalf("ожидался ReadyForRelease=true после закрытия отклонения: %+v, err=%v", rbeAfter, err)
	}

	rel, err := f.svc.ReleaseBatch(ctx, f.qa, batch.ID, ReleaseBatchRequest{
		Decision: BatchReleased, Reason: "Серия соответствует требованиям спецификации и GMP", ReAuthConfirmed: true,
	})
	if err != nil || rel.Decision != BatchReleased || rel.QASignatureID == "" {
		t.Fatalf("ожидался успешный выпуск серии QA: %+v, err=%v", rel, err)
	}
	finalBatch, _ := f.svc.GetBatch(ctx, batch.ID)
	if finalBatch.Status != BatchReleased {
		t.Fatalf("ожидался финальный статус RELEASED, получен %s", finalBatch.Status)
	}
}
