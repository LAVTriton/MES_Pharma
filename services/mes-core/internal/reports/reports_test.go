package reports_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/ebr"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/reports"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/weighdispense"
)

// TestOQ25_SignedBatchDossierHTMLGenealogyDeviationsAndAuditExport проверяет генерацию
// подписанного регламентного досье eBR, проверку SHA-256 и подписи, защиту HTML от XSS,
// отчёты прослеживаемости, отклонений и верифицированный экспорт audit_trail.
func TestOQ25_SignedBatchDossierHTMLGenealogyDeviationsAndAuditExport(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	prov, err := crypto.NewEphemeralEd25519Provider("v1")
	if err != nil {
		t.Fatalf("ошибка криптопровайдера: %v", err)
	}
	auditSvc, err := audit.NewService(audit.NewMemoryRepository(), prov, audit.NoopAnchorSink{})
	if err != nil {
		t.Fatalf("ошибка audit.Service: %v", err)
	}
	esignSvc, err := esign.NewService(prov, auditSvc, nil, 120*time.Second)
	if err != nil {
		t.Fatalf("ошибка esign.Service: %v", err)
	}
	eqSvc, _ := equipment.NewService(auditSvc, esignSvc)
	recSvc, _ := recipes.NewService(auditSvc, esignSvc)
	invSvc, _ := inventory.NewService(auditSvc, esignSvc)
	simDev := weighdispense.NewSimulatedDeviceClient()
	wdSvc, _ := weighdispense.NewService(auditSvc, esignSvc, eqSvc, recSvc, invSvc, simDev, simDev)
	ebrSvc, _ := ebr.NewService(auditSvc, esignSvc, eqSvc, recSvc, wdSvc)
	repSvc, err := reports.NewService(prov, auditSvc, esignSvc, eqSvc, recSvc, invSvc, wdSvc, ebrSvc)
	if err != nil {
		t.Fatalf("ошибка reports.NewService: %v", err)
	}

	qa := auth.Principal{
		ID: "u-qa", Login: "qa.lead", FullName: "Руководитель ОКК",
		Roles: []auth.Role{auth.RoleQA}, AuthTime: now, TerminalID: "TERM-QA", ClientIP: "127.0.0.1",
	}
	op := auth.Principal{
		ID: "u-op", Login: "op.ivanov", FullName: "Оператор Иванов",
		Roles: []auth.Role{auth.RoleOperator}, AuthTime: now, TerminalID: "TERM-OP", ClientIP: "127.0.0.1",
	}

	cht := now.Add(48 * time.Hour)
	room, err := eqSvc.CreateRoom(ctx, qa, equipment.CreateRoomRequest{
		SiteCode: "SITE-01", AreaCode: "SOLID-01", Code: "RM-01", Name: "Чистое помещение D", CleanClass: "D",
		Status: equipment.StatusClean, CleanHoldUntil: &cht,
	})
	if err != nil {
		t.Fatalf("ошибка создания помещения: %v", err)
	}
	calDue := now.Add(30 * 24 * time.Hour)
	mixer, err := eqSvc.CreateEquipment(ctx, qa, equipment.CreateEquipmentRequest{
		RoomID: room.ID, Code: "MX-01", Name: "Смеситель V-образный <script>alert(1)</script>", Kind: "MIXER",
		CalibrationDueAt: &calDue,
	})
	if err != nil {
		t.Fatalf("ошибка создания оборудования: %v", err)
	}
	if _, err := eqSvc.ChangeStatus(ctx, qa, mixer.ID, equipment.StatusChangeRequest{
		Status: equipment.StatusClean, CleanHoldUntil: &cht, Reason: "валидированная мойка",
	}); err != nil {
		t.Fatalf("ошибка перевода в CLEAN: %v", err)
	}

	rec, err := recSvc.Create(ctx, qa, recipes.CreateRecipeRequest{
		Code: "MBR-REP-01", ProductCode: "PRD-01", ProductName: "Тестовый препарат", DosageForm: "TABLETS",
		VersionMajor: 1, VersionMinor: 0,
		Blocks: []recipes.BuildingBlock{
			{Sequence: 1, Code: "STEP-MIX", Type: recipes.BlockMixing, Title: "Смешивание субстанции"},
		},
	})
	if err != nil {
		t.Fatalf("ошибка создания MBR: %v", err)
	}
	if _, err := recSvc.SubmitForReview(ctx, qa, rec.ID, "на утверждение"); err != nil {
		t.Fatalf("ошибка отправки на ревью: %v", err)
	}
	if _, err := recSvc.Approve(ctx, qa, rec.ID, recipes.ApproveRequest{Reason: "утверждение MBR", ReAuthConfirmed: true}); err != nil {
		t.Fatalf("ошибка утверждения MBR: %v", err)
	}

	perfSig, err := esignSvc.Sign(ctx, op, esign.SignRequest{
		EntityType: "LINE_CLEARANCE", EntityID: mixer.ID, Meaning: esign.MeaningPerformedBy,
		Payload: `{"batch":"B-REP-001"}`, Reason: "проверка очистки линии оператором", ReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatalf("ошибка ЭП оператора: %v", err)
	}
	verSig, err := esignSvc.Cosign(ctx, qa, esign.CosignRequest{
		ParentSignatureID: perfSig.ID, Meaning: esign.MeaningVerifiedBy,
		Reason: "подтверждение очистки линии ОКК", ReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatalf("ошибка ЭП проверяющего: %v", err)
	}
	if _, err := eqSvc.RecordLineClearance(ctx, op, mixer.ID, equipment.LineClearanceRequest{
		BatchNumber:          "B-REP-001",
		Checklist:            []equipment.ChecklistItem{{Code: "CL-1", Description: "Отсутствие остатков предыдущей серии", Checked: true}},
		PerformerSignatureID: perfSig.ID,
		VerifierSignatureID:  verSig.ID,
		ValidHours:           24,
	}); err != nil {
		t.Fatalf("ошибка Line Clearance: %v", err)
	}

	batch, err := ebrSvc.CreateBatchOrder(ctx, op, ebr.CreateBatchRequest{
		BatchNumber: "B-REP-001", RecipeID: rec.ID, PrimaryEquipmentID: mixer.ID, PlannedSizeMg: 1000000,
	})
	if err != nil {
		t.Fatalf("ошибка создания серии: %v", err)
	}
	if _, err := ebrSvc.StartBatch(ctx, op, batch.ID, ebr.StartBatchRequest{Note: "старт"}); err != nil {
		t.Fatalf("ошибка запуска серии: %v", err)
	}

	tempVal := 28.5
	tempMin, tempMax := 18.0, 25.0
	_, devs, err := ebrSvc.ExecuteStep(ctx, op, batch.ID, ebr.ExecuteStepRequest{
		StepCode: "STEP-MIX",
		IPCInputs: []ebr.IPCInput{
			{Name: "Температура смеси", NumericValue: &tempVal, Min: &tempMin, Max: &tempMax, Unit: "C", Severity: ebr.SeverityMajor},
		},
		Reason: "выполнение шага смешивания", ReAuthConfirmed: true,
	})
	if err != nil || len(devs) != 1 {
		t.Fatalf("ожидалось 1 отклонение IPC: devs=%d, err=%v", len(devs), err)
	}
	if _, err := ebrSvc.ResolveDeviation(ctx, qa, devs[0].ID, ebr.ResolveDeviationRequest{
		CAPAJustification: "подтверждена стабильность профиля", ResolutionAction: "принять с мониторингом", ReAuthConfirmed: true,
	}); err != nil {
		t.Fatalf("ошибка закрытия отклонения: %v", err)
	}
	if _, err := ebrSvc.ReleaseBatch(ctx, qa, batch.ID, ebr.ReleaseBatchRequest{
		Decision: ebr.BatchReleased, Reason: "серия соответствует спецификации", ReAuthConfirmed: true,
	}); err != nil {
		t.Fatalf("ошибка выпуска серии: %v", err)
	}

	// 1. Генерация и верификация подписанного досье eBR.
	dossier, err := repSvc.GenerateBatchDossier(ctx, qa, batch.ID)
	if err != nil {
		t.Fatalf("ошибка генерации досье: %v", err)
	}
	if dossier.PayloadSHA256 == "" || dossier.SignatureB64 == "" || dossier.Payload.ReleaseDecision == nil {
		t.Fatalf("досье должно содержать SHA-256, подпись и решение QA")
	}
	valid, err := repSvc.VerifyBatchDossier(ctx, dossier)
	if err != nil || !valid {
		t.Fatalf("подлинное досье должно проходить криптографическую верификацию: valid=%v, err=%v", valid, err)
	}

	// Проверка обнаружения подделки содержимого.
	tampered := dossier
	tampered.Payload.Batch.ProductName = "ПОДДЕЛЬНЫЙ ПРЕПАРАТ"
	if ok, _ := repSvc.VerifyBatchDossier(ctx, tampered); ok {
		t.Fatalf("подделанное досье не должно проходить верификацию")
	}

	// 2. Печатный HTML и защита от XSS.
	htmlBytes, err := reports.RenderDossierHTML(dossier)
	if err != nil {
		t.Fatalf("ошибка генерации HTML: %v", err)
	}
	htmlStr := string(htmlBytes)
	if strings.Contains(htmlStr, "<script>alert(1)</script>") {
		t.Fatalf("обнаружена уязвимость XSS: неэкранированный тег <script> в HTML досье")
	}
	if !strings.Contains(htmlStr, dossier.PayloadSHA256) || !strings.Contains(htmlStr, "B-REP-001") {
		t.Fatalf("HTML досье должно содержать номер серии и контрольную сумму SHA-256")
	}

	// 3. Отчёт прослеживаемости, реестр отклонений и верифицированный экспорт audit_trail.
	genRep, err := repSvc.GenerateGenealogyReport(ctx, qa, "B-REP-001", "", "")
	if err != nil || genRep.PayloadSHA256 == "" {
		t.Fatalf("ошибка отчёта прослеживаемости: %v", err)
	}
	devRep, err := repSvc.GenerateDeviationReport(ctx, qa, batch.ID)
	if err != nil || devRep.TotalDeviations != 1 || devRep.ClosedDeviations != 1 {
		t.Fatalf("неожиданный отчёт по отклонениям: %+v (err=%v)", devRep, err)
	}
	audRep, err := repSvc.ExportAuditReport(ctx, qa, audit.Filter{Limit: 200})
	if err != nil || !audRep.Verification.Valid || audRep.Total == 0 {
		t.Fatalf("ошибка верифицированного экспорта audit_trail: valid=%v, total=%d, err=%v", audRep.Verification.Valid, audRep.Total, err)
	}
}
