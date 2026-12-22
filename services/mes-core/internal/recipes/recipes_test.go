package recipes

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

func setupRecipesTest(t *testing.T) (*Service, *audit.Service) {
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
	svc, err := NewService(auditSvc, esignSvc)
	if err != nil {
		t.Fatal(err)
	}
	return svc, auditSvc
}

func makePrincipal(id, login string, role auth.Role) auth.Principal {
	return auth.Principal{
		ID:         id,
		Login:      login,
		FullName:   login,
		Roles:      []auth.Role{role},
		AuthTime:   time.Now().UTC(),
		TerminalID: "TERM-QA01",
		ClientIP:   "10.0.2.10",
	}
}

// TestOQ14_MBRLifecycleAndPotencyCompensation проверяет требования GAMP 5 OQ-14:
// - жизненный цикл MBR (DRAFT -> IN_REVIEW -> APPROVED -> SUPERSEDED);
// - утверждение разрешено только роли QA с электронной подписью 21 CFR Part 11;
// - запрет редактирования утверждённой версии;
// - точный целочисленный расчёт компенсации активности АФС (Potency Compensation) и допусков [min_mg, max_mg].
func TestOQ14_MBRLifecycleAndPotencyCompensation(t *testing.T) {
	svc, auditSvc := setupRecipesTest(t)
	ctx := context.Background()

	sup := makePrincipal("guid-sup-1", "smirnova.sup", auth.RoleSupervisor)
	qa := makePrincipal("guid-qa-1", "petrova.qa", auth.RoleQA)

	blocks := []BuildingBlock{
		{Sequence: 1, Code: "BLK-LC", Type: BlockLineClearance, Title: "Очистка весовой кабины"},
		{
			Sequence:        2,
			Code:            "BLK-WD-API",
			Type:            BlockWeighAndDispense,
			Title:           "Отвешивание АФС Парацетамол",
			MaterialCode:    "API-PAR-01",
			PotencyAdjusted: true,
			PotencyBasis:    "ANHYDROUS",
			Tolerance: ToleranceSpec{
				NominalMg:       10_000_000, // 10 кг
				TolerancePct:    0.5,
				DisplayUnit:     "kg",
				RequireFourEyes: true,
			},
		},
	}

	v1, err := svc.Create(ctx, sup, CreateRecipeRequest{
		Code: "MBR-PAR-500", ProductCode: "PROD-PAR-500", ProductName: "Парацетамол 500 мг",
		DosageForm: "SOLID", VersionMajor: 1, VersionMinor: 0, Blocks: blocks,
	})
	if err != nil {
		t.Fatal(err)
	}
	if v1.Status != StatusDraft {
		t.Fatalf("ожидался статус DRAFT, получен %s", v1.Status)
	}

	if _, err := svc.SubmitForReview(ctx, sup, v1.ID, "Передача v1.0 на проверку QA"); err != nil {
		t.Fatal(err)
	}

	// Попытка утверждения не-QA (supervisor) должна быть отклонена.
	if _, err := svc.Approve(ctx, sup, v1.ID, ApproveRequest{Reason: "Попытка утверждения", ReAuthConfirmed: true}); !errors.Is(err, ErrQARoleRequired) {
		t.Fatalf("ожидалась ошибка ErrQARoleRequired, получено: %v", err)
	}

	// Утверждение ролью QA с электронной подписью.
	v1Approved, err := svc.Approve(ctx, qa, v1.ID, ApproveRequest{Reason: "Рецептура соответствует нормативной документации", ReAuthConfirmed: true})
	if err != nil {
		t.Fatal(err)
	}
	if v1Approved.Status != StatusApproved || v1Approved.ApprovalSignatureID == "" {
		t.Fatalf("ожидался статус APPROVED и электронная подпись, получено: %+v", v1Approved)
	}

	// Запрет редактирования утверждённой версии.
	if _, err := svc.UpdateDraft(ctx, sup, v1Approved.ID, blocks, "Попытка правки"); !errors.Is(err, ErrRecipeImmutable) {
		t.Fatalf("ожидалась ошибка ErrRecipeImmutable, получено: %v", err)
	}

	// Утверждение v1.1 автоматически переводит v1.0 в SUPERSEDED.
	v11, err := svc.Create(ctx, sup, CreateRecipeRequest{
		Code: "MBR-PAR-500", ProductCode: "PROD-PAR-500", ProductName: "Парацетамол 500 мг",
		DosageForm: "SOLID", VersionMajor: 1, VersionMinor: 1, Blocks: blocks,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.SubmitForReview(ctx, sup, v11.ID, "Обновление допусков")
	if _, err := svc.Approve(ctx, qa, v11.ID, ApproveRequest{Reason: "Утверждение v1.1", ReAuthConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	v1After, _ := svc.Get(ctx, v1.ID)
	if v1After.Status != StatusSuperseded {
		t.Fatalf("ожидался автоматический переход v1.0 в SUPERSEDED, получено %s", v1After.Status)
	}

	// Расчёт компенсации активности АФС (Potency Compensation):
	// target = 10_000_000 мг (10 кг), assay = 98.5%, moisture = 0.4%, basis = ANHYDROUS, tol = 0.5%
	// factor = 0.985 * 0.996 = 0.98106
	// compensated = round(10_000_000 / 0.98106) = 10_193_056 мг
	res, err := CalculatePotencyCompensatedMass(PotencyInput{
		TargetActiveMg:  10_000_000,
		AssayPercent:    98.5,
		MoisturePercent: 0.4,
		PotencyBasis:    "ANHYDROUS",
		TolerancePct:    0.5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.CompensatedMassMg != 10_193_056 {
		t.Fatalf("ожидалась скорректированная масса 10193056 мг, получено %d мг", res.CompensatedMassMg)
	}
	if res.MinMassMg != 10_193_056-res.ToleranceMg || res.MaxMassMg != 10_193_056+res.ToleranceMg {
		t.Fatalf("некорректные границы взвешивания: [%d, %d] при допуске %d", res.MinMassMg, res.MaxMassMg, res.ToleranceMg)
	}

	verify, err := auditSvc.VerifyChain(ctx)
	if err != nil || !verify.Valid {
		t.Fatalf("нарушена целостность audit_trail: %+v err=%v", verify, err)
	}
}
