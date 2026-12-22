package integrations_test

import (
	"context"
	"errors"
	"testing"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/integrations"
)

func newTestAudit(t *testing.T) *audit.Service {
	t.Helper()
	prov, err := crypto.NewEphemeralEd25519Provider("v1")
	if err != nil {
		t.Fatalf("ошибка создания криптопровайдера: %v", err)
	}
	svc, err := audit.NewService(audit.NewMemoryRepository(), prov, audit.NoopAnchorSink{})
	if err != nil {
		t.Fatalf("ошибка создания audit.Service: %v", err)
	}
	return svc
}

func qaPrincipal() auth.Principal {
	return auth.Principal{
		ID:         "qa-1",
		Login:      "qa.user",
		FullName:   "Специалист ОКК",
		Roles:      []auth.Role{auth.RoleQA},
		TerminalID: "TERM-QA-01",
		ClientIP:   "127.0.0.1",
	}
}

// TestOQ21_ProdSimulatorProhibitionAndFailClosed проверяет программный запрет симуляторов в PROD
// и Fail-Closed отказ при отсутствии промышленного MES_INTEGRATION_HUB_URL.
func TestOQ21_ProdSimulatorProhibitionAndFailClosed(t *testing.T) {
	auditSvc := newTestAudit(t)
	if _, err := integrations.NewService(integrations.Config{Env: "prod", Mode: integrations.ModeSimulator}, auditSvc); !errors.Is(err, integrations.ErrSimulatorForbiddenInProd) {
		t.Fatalf("ожидался запрет SIMULATOR в PROD, получено: %v", err)
	}

	prodSvc, err := integrations.NewService(integrations.Config{Env: "prod"}, auditSvc)
	if err != nil {
		t.Fatalf("инициализация PROD-сервиса без URL должна работать в Fail-Closed: %v", err)
	}
	if _, err := prodSvc.FetchERPOrders(context.Background(), qaPrincipal()); !errors.Is(err, integrations.ErrFailClosedNotConfigured) {
		t.Fatalf("ожидался Fail-Closed отказ при отсутствии URL в PROD, получено: %v", err)
	}

	if _, err := integrations.NewService(integrations.Config{Env: "prod", HubURL: "http://hub.internal:8092"}, auditSvc); !errors.Is(err, integrations.ErrInvalidInput) {
		t.Fatalf("ожидался запрет http:// в среде PROD, получено: %v", err)
	}
	if _, err := integrations.NewService(integrations.Config{Env: "prod", HubURL: "https://hub.internal:8092"}, auditSvc); err != nil {
		t.Fatalf("ожидалось принятие https:// в среде PROD, получено: %v", err)
	}
}

// TestOQ22_ERPOrdersGoodsIssueBatchConfirmationAndIdempotency проверяет автономную интеграцию с ERP:
// получение заказов, списание сырья, подтверждение выпуска серии, идемпотентность и журнал событий.
func TestOQ22_ERPOrdersGoodsIssueBatchConfirmationAndIdempotency(t *testing.T) {
	svc, err := integrations.NewService(integrations.Config{Env: "test", Mode: integrations.ModeSimulator}, newTestAudit(t))
	if err != nil {
		t.Fatalf("ошибка создания сервиса: %v", err)
	}
	ctx := context.Background()
	p := qaPrincipal()

	orders, err := svc.FetchERPOrders(ctx, p)
	if err != nil || len(orders) < 2 {
		t.Fatalf("ожидалось не менее 2 заказов ERP, получено %d (err=%v)", len(orders), err)
	}

	giAck, err := svc.PostGoodsIssueToERP(ctx, p, integrations.GoodsIssueRequest{
		IdempotencyKey: "gi-key-1",
		OrderID:        orders[0].OrderID,
		BatchNumber:    orders[0].BatchNumber,
		MaterialCode:   "API-PARA",
		HUCode:         "HU-0001",
		QuantityMg:     500000,
	})
	if err != nil || giAck.ERPDocumentID == "" || giAck.IdempotentReplay {
		t.Fatalf("неожиданный ответ списания сырья: %+v (err=%v)", giAck, err)
	}

	bcReq := integrations.BatchConfirmationRequest{
		IdempotencyKey: "bc-key-1",
		OrderID:        orders[0].OrderID,
		BatchNumber:    orders[0].BatchNumber,
		ProductCode:    orders[0].ProductCode,
		YieldMg:        49500000,
		Decision:       "RELEASED",
	}
	ack1, err := svc.ConfirmBatchToERP(ctx, p, bcReq)
	if err != nil || ack1.IdempotentReplay {
		t.Fatalf("первое подтверждение выпуска серии не удалось: %+v (err=%v)", ack1, err)
	}
	ack2, err := svc.ConfirmBatchToERP(ctx, p, bcReq)
	if err != nil || !ack2.IdempotentReplay || ack2.ERPDocumentID != ack1.ERPDocumentID {
		t.Fatalf("повторное подтверждение с тем же idempotency_key должно вернуть дубликат: %+v (err=%v)", ack2, err)
	}

	events := svc.ListEvents("ERP")
	if len(events) != 4 {
		t.Fatalf("ожидалось 4 события ERP в журнале, получено %d", len(events))
	}
}

// TestOQ23_LIMSSampleCoAAndOOSScenario проверяет интеграцию с LIMS: заявку пробы, CoA и сценарий OOS.
func TestOQ23_LIMSSampleCoAAndOOSScenario(t *testing.T) {
	svc, err := integrations.NewService(integrations.Config{Env: "test", Mode: integrations.ModeSimulator}, newTestAudit(t))
	if err != nil {
		t.Fatalf("ошибка создания сервиса: %v", err)
	}
	ctx := context.Background()
	p := qaPrincipal()

	ticket, err := svc.RequestLIMSSample(ctx, p, integrations.SampleAnalysisRequest{
		IdempotencyKey: "smp-1",
		SampleCode:     "SMP-2026-01",
		BatchNumber:    "B-2026-041",
		LotNumber:      "LOT-API-001",
		MaterialCode:   "API-PARA",
		AnalysisType:   "ASSAY_AND_MOISTURE",
	})
	if err != nil || ticket.TicketID == "" {
		t.Fatalf("ошибка регистрации пробы LIMS: %+v (err=%v)", ticket, err)
	}

	coaPass, err := svc.FetchLIMSCoA(ctx, p, "LOT-API-001")
	if err != nil || coaPass.Decision != "PASS" || coaPass.AssayPercent != 98.5 {
		t.Fatalf("неожиданный CoA PASS: %+v (err=%v)", coaPass, err)
	}

	coaFail, err := svc.FetchLIMSCoA(ctx, p, "LOT-OOS-999")
	if err != nil || coaFail.Decision != "FAIL" || coaFail.OOSReason == "" {
		t.Fatalf("ожидался CoA OOS/FAIL: %+v (err=%v)", coaFail, err)
	}
}

// TestOQ24_SerializationOrderDuplicatesAggregationAndDropout проверяет эмиссию SGTIN,
// запрет дубликатов при агрегации в SSCC и отбраковку кодов.
func TestOQ24_SerializationOrderDuplicatesAggregationAndDropout(t *testing.T) {
	svc, err := integrations.NewService(integrations.Config{Env: "test", Mode: integrations.ModeSimulator}, newTestAudit(t))
	if err != nil {
		t.Fatalf("ошибка создания сервиса: %v", err)
	}
	ctx := context.Background()
	p := qaPrincipal()

	ord, err := svc.OrderSerializationCodes(ctx, p, integrations.OrderCodesRequest{
		IdempotencyKey: "ser-ord-1",
		GTIN:           "04601234567890",
		BatchNumber:    "B-2026-041",
		Quantity:       3,
	})
	if err != nil || len(ord.Codes) != 3 {
		t.Fatalf("ожидалось 3 кода SGTIN: %+v (err=%v)", ord, err)
	}

	// Попытка передать дубликат SGTIN в одном запросе агрегации должна блокироваться.
	if _, err := svc.AggregateSerializationCodes(ctx, p, integrations.AggregationReportRequest{
		IdempotencyKey: "agg-dup-in-req",
		BatchNumber:    "B-2026-041",
		ParentSSCC:     "00046012345678900001",
		ContainerLevel: "CASE",
		ChildCodes:     []string{ord.Codes[0].SGTIN, ord.Codes[0].SGTIN},
	}); !errors.Is(err, integrations.ErrConflict) {
		t.Fatalf("ожидался ErrConflict при дубликате SGTIN в агрегации, получено: %v", err)
	}

	agg, err := svc.AggregateSerializationCodes(ctx, p, integrations.AggregationReportRequest{
		IdempotencyKey: "agg-ok-1",
		BatchNumber:    "B-2026-041",
		ParentSSCC:     "00046012345678900001",
		ContainerLevel: "CASE",
		ChildCodes:     []string{ord.Codes[0].SGTIN, ord.Codes[1].SGTIN},
	})
	if err != nil || agg.AggregatedCount != 2 {
		t.Fatalf("ошибка агрегации SGTIN: %+v (err=%v)", agg, err)
	}

	// Отбраковка третьего кода и запрет его агрегации.
	if _, err := svc.DropoutSerializationCodes(ctx, p, integrations.DropoutReportRequest{
		IdempotencyKey: "drop-1",
		BatchNumber:    "B-2026-041",
		SGTINs:         []string{ord.Codes[2].SGTIN},
		Reason:         "нечитаемый DataMatrix",
	}); err != nil {
		t.Fatalf("ошибка отбраковки кода: %v", err)
	}

	if _, err := svc.AggregateSerializationCodes(ctx, p, integrations.AggregationReportRequest{
		IdempotencyKey: "agg-dropped",
		BatchNumber:    "B-2026-041",
		ParentSSCC:     "00046012345678900002",
		ContainerLevel: "PALLET",
		ChildCodes:     []string{ord.Codes[2].SGTIN},
	}); !errors.Is(err, integrations.ErrConflict) {
		t.Fatalf("ожидался ErrConflict при попытке агрегации отбракованного кода, получено: %v", err)
	}
}
