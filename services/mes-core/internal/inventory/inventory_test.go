package inventory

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

func setupInventoryTest(t *testing.T, base time.Time) (*Service, *audit.Service) {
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
	svc.SetClock(func() time.Time { return base })
	return svc, auditSvc
}

func testUser(id, login string, role auth.Role) auth.Principal {
	return auth.Principal{
		ID:         id,
		Login:      login,
		FullName:   login,
		Roles:      []auth.Role{role},
		AuthTime:   time.Now().UTC(),
		TerminalID: "TERM-WH01",
		ClientIP:   "10.0.3.20",
	}
}

// TestOQ15_FEFO_QualityStatusAndGenealogy проверяет требования GAMP 5 OQ-15:
// - автоматический подбор FEFO (ближайший срок годности первым);
// - жёсткая блокировка (Fail-Closed) партий QUARANTINE, REJECTED и EXPIRED;
// - запрет перевода статуса качества не-QA и запрет возврата из REJECTED в APPROVED;
// - прямая и обратная прослеживаемость (Genealogy).
func TestOQ15_FEFO_QualityStatusAndGenealogy(t *testing.T) {
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	svc, auditSvc := setupInventoryTest(t, base)
	ctx := context.Background()

	op := testUser("guid-op-1", "ivanov.op", auth.RoleOperator)
	qa := testUser("guid-qa-1", "petrova.qa", auth.RoleQA)

	// 1. Партия просроченная (expiry вчера) — будет одобрена, но должна быть заблокирована по сроку годности.
	lotExpired, err := svc.CreateLot(ctx, op, CreateLotRequest{
		MaterialCode: "API-PAR-01", MaterialName: "Парацетамол субстанция", SupplierLot: "SUP-EXP", InternalLot: "LOT-EXP",
		CoA: CoA{Number: "COA-01", AssayPercent: 99.0, PotencyBasis: "AS_IS"}, ExpiryDate: base.Add(-24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.ChangeQualityStatus(ctx, qa, lotExpired.ID, ChangeQualityStatusRequest{Status: StatusApproved, Reason: "Тест просроченной партии", ReAuthConfirmed: true})
	huExpired, _ := svc.CreateHU(ctx, op, CreateHURequest{HUCode: "HU-EXP", LotID: lotExpired.ID, QuantityMg: 20_000_000, StorageZone: "Z-A"})

	// 2. Партия в карантине (QUARANTINE).
	lotQuar, _ := svc.CreateLot(ctx, op, CreateLotRequest{
		MaterialCode: "API-PAR-01", MaterialName: "Парацетамол субстанция", SupplierLot: "SUP-Q", InternalLot: "LOT-QUAR",
		CoA: CoA{Number: "COA-02", AssayPercent: 99.0, PotencyBasis: "AS_IS"}, ExpiryDate: base.Add(30 * 24 * time.Hour),
	})
	huQuar, _ := svc.CreateHU(ctx, op, CreateHURequest{HUCode: "HU-QUAR", LotID: lotQuar.ID, QuantityMg: 20_000_000, StorageZone: "Z-Q"})

	// 3. Партия забракованная (REJECTED) — проверка запрета возврата в APPROVED и запрета отпуска.
	lotRej, _ := svc.CreateLot(ctx, op, CreateLotRequest{
		MaterialCode: "API-PAR-01", MaterialName: "Парацетамол субстанция", SupplierLot: "SUP-R", InternalLot: "LOT-REJ",
		CoA: CoA{Number: "COA-03", AssayPercent: 95.0, PotencyBasis: "AS_IS"}, ExpiryDate: base.Add(60 * 24 * time.Hour),
	})
	// Не-QA не может менять статус качества.
	if _, err := svc.ChangeQualityStatus(ctx, op, lotRej.ID, ChangeQualityStatusRequest{Status: StatusRejected, Reason: "Попытка оператора", ReAuthConfirmed: true}); !errors.Is(err, ErrQARoleRequired) {
		t.Fatalf("ожидалась ошибка ErrQARoleRequired, получено: %v", err)
	}
	if _, err := svc.ChangeQualityStatus(ctx, qa, lotRej.ID, ChangeQualityStatusRequest{Status: StatusRejected, Reason: "Несоответствие по примесям", ReAuthConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ChangeQualityStatus(ctx, qa, lotRej.ID, ChangeQualityStatusRequest{Status: StatusApproved, Reason: "Попытка возврата брака", ReAuthConfirmed: true}); !errors.Is(err, ErrRejectedLotImmutable) {
		t.Fatalf("ожидалась ошибка ErrRejectedLotImmutable, получено: %v", err)
	}
	huRej, _ := svc.CreateHU(ctx, op, CreateHURequest{HUCode: "HU-REJ", LotID: lotRej.ID, QuantityMg: 20_000_000, StorageZone: "Z-R"})

	// 4. Две одобренные действующие партии: LOT-LATER (+180д) и LOT-SOONER (+90д). FEFO обязан выбрать LOT-SOONER первой.
	lotLater, _ := svc.CreateLot(ctx, op, CreateLotRequest{
		MaterialCode: "API-PAR-01", MaterialName: "Парацетамол субстанция", SupplierLot: "SUP-2", InternalLot: "LOT-LATER",
		CoA: CoA{Number: "COA-04", AssayPercent: 99.2, PotencyBasis: "AS_IS"}, ExpiryDate: base.Add(180 * 24 * time.Hour),
	})
	_, _ = svc.ChangeQualityStatus(ctx, qa, lotLater.ID, ChangeQualityStatusRequest{Status: StatusApproved, Reason: "Одобрено ОКК", ReAuthConfirmed: true})
	huLater, _ := svc.CreateHU(ctx, op, CreateHURequest{HUCode: "HU-LATER", LotID: lotLater.ID, QuantityMg: 15_000_000, StorageZone: "Z-A"})

	lotSooner, _ := svc.CreateLot(ctx, op, CreateLotRequest{
		MaterialCode: "API-PAR-01", MaterialName: "Парацетамол субстанция", SupplierLot: "SUP-1", InternalLot: "LOT-SOONER",
		CoA: CoA{Number: "COA-05", AssayPercent: 98.5, PotencyBasis: "AS_IS"}, ExpiryDate: base.Add(90 * 24 * time.Hour),
	})
	_, _ = svc.ChangeQualityStatus(ctx, qa, lotSooner.ID, ChangeQualityStatusRequest{Status: StatusApproved, Reason: "Одобрено ОКК", ReAuthConfirmed: true})
	huSooner, _ := svc.CreateHU(ctx, op, CreateHURequest{HUCode: "HU-SOONER", LotID: lotSooner.ID, QuantityMg: 10_000_000, StorageZone: "Z-A"})

	// Проверка FEFO на 12 кг: должно взять 10 кг из HU-SOONER и 2 кг из HU-LATER.
	fefo, err := svc.AllocateFEFO(ctx, "API-PAR-01", 12_000_000, base)
	if err != nil {
		t.Fatal(err)
	}
	if len(fefo.Items) != 2 || fefo.Items[0].HUCode != "HU-SOONER" || fefo.Items[0].AllocatedMg != 10_000_000 ||
		fefo.Items[1].HUCode != "HU-LATER" || fefo.Items[1].AllocatedMg != 2_000_000 {
		t.Fatalf("некорректный подбор FEFO: %+v", fefo.Items)
	}

	// Прямой отпуск из QUARANTINE / REJECTED / EXPIRED должен жёстко блокироваться.
	for _, badHU := range []HandlingUnit{huQuar, huRej, huExpired} {
		if _, err := svc.RecordMovement(ctx, op, MovementRequest{
			Type: MoveIssueToBatch, HUID: badHU.ID, BatchNumber: "B2026-500", QuantityMg: 1_000_000, Reason: "Попытка отпуска",
		}); !errors.Is(err, ErrLotNotApproved) {
			t.Fatalf("ожидалась блокировка отпуска для %s, получено: %v", badHU.HUCode, err)
		}
	}

	// Успешный отпуск одобренного сырья в серию и проверка прослеживаемости (Genealogy).
	if _, err := svc.RecordMovement(ctx, op, MovementRequest{
		Type: MoveIssueToBatch, HUID: huSooner.ID, BatchNumber: "B2026-500", QuantityMg: 5_000_000, Reason: "Отвешивание АФС в серию B2026-500",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RecordMovement(ctx, op, MovementRequest{
		Type: MoveIssueToBatch, HUID: huLater.ID, BatchNumber: "B2026-500", QuantityMg: 2_000_000, Reason: "Довешивание АФС в серию B2026-500",
	}); err != nil {
		t.Fatal(err)
	}

	byBatch, err := svc.GetGenealogy(ctx, "B2026-500", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(byBatch.RelatedLots) != 2 || len(byBatch.RelatedHUs) != 2 {
		t.Fatalf("ожидались 2 партии и 2 HU в прослеживаемости серии B2026-500, получено: %+v", byBatch)
	}

	byLot, err := svc.GetGenealogy(ctx, "", lotSooner.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(byLot.RelatedBatches) != 1 || byLot.RelatedBatches[0] != "B2026-500" {
		t.Fatalf("ожидалась серия B2026-500 в прямой прослеживаемости партии LOT-SOONER, получено: %+v", byLot)
	}

	verify, err := auditSvc.VerifyChain(ctx)
	if err != nil || !verify.Valid {
		t.Fatalf("нарушена целостность audit_trail: %+v err=%v", verify, err)
	}
}
