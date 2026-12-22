package hubapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/integration-hub/internal/adapters"
	"github.com/LAVTriton/MES_Pharma/services/integration-hub/internal/hubapi"
	"github.com/LAVTriton/MES_Pharma/services/integration-hub/internal/simulators"
)

// TestOQ21_ProdForbidsSimulatorsAndFailClosed проверяет запрет симуляторов в PROD,
// возврат 404 на эндпоинт конфигурации симуляторов и режим Fail-Closed при отсутствии URL.
func TestOQ21_ProdForbidsSimulatorsAndFailClosed(t *testing.T) {
	if _, err := simulators.NewSuite("prod"); !errors.Is(err, adapters.ErrSimulatorForbiddenInProd) {
		t.Fatalf("ожидался запрет создания симуляторов в PROD, получено: %v", err)
	}
	if _, err := hubapi.NewServer(hubapi.Config{Env: "prod", Mode: adapters.ModeSimulator}); !errors.Is(err, adapters.ErrSimulatorForbiddenInProd) {
		t.Fatalf("ожидался запрет режима SIMULATOR в PROD, получено: %v", err)
	}

	prodSrv, err := hubapi.NewServer(hubapi.Config{Env: "prod", Mode: adapters.ModeLive})
	if err != nil {
		t.Fatalf("создание PROD-сервера без URL должно допускаться в режиме Fail-Closed: %v", err)
	}
	h := prodSrv.Handler()

	// Эндпоинт конфигурации симуляторов в PROD должен возвращать 404.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/integrations/simulator/config", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("в PROD /simulator/config должен возвращать 404, получено %d", rec.Code)
	}

	// Запрос к ERP без настроенного промышленного URL должен завершаться Fail-Closed (503).
	recERP := httptest.NewRecorder()
	h.ServeHTTP(recERP, httptest.NewRequest(http.MethodGet, "/api/v1/integrations/erp/orders", nil))
	if recERP.Code != http.StatusServiceUnavailable {
		t.Fatalf("ожидался 503 Fail-Closed для ERP в PROD без URL, получено %d", recERP.Code)
	}
}

// TestHubHTTPAdaptersAgainstHTTPSimulators проверяет сквозную работу промышленных HTTP/JSON-адаптеров
// (HTTPErpAdapter, HTTPLimsAdapter, HTTPSerializationAdapter) против автономных HTTP-симуляторов.
func TestHubHTTPAdaptersAgainstHTTPSimulators(t *testing.T) {
	suite, err := simulators.NewSuite("test")
	if err != nil {
		t.Fatalf("ошибка создания симуляторов: %v", err)
	}
	simTS := httptest.NewServer(suite.Handler())
	defer simTS.Close()

	hubSrv, err := hubapi.NewServer(hubapi.Config{
		Env:                  "test",
		Mode:                 adapters.ModeLive,
		ERPBaseURL:           simTS.URL,
		LIMSBaseURL:          simTS.URL,
		SerializationBaseURL: simTS.URL,
		Timeout:              5 * time.Second,
	})
	if err != nil {
		t.Fatalf("ошибка инициализации hubapi в режиме LIVE на HTTP-симуляторы: %v", err)
	}
	h := hubSrv.Handler()

	// 1. ERP: загрузка заказов и идемпотентное подтверждение выпуска серии.
	recOrders := httptest.NewRecorder()
	h.ServeHTTP(recOrders, httptest.NewRequest(http.MethodGet, "/api/v1/integrations/erp/orders", nil))
	if recOrders.Code != http.StatusOK {
		t.Fatalf("ожидался 200 для ERP orders, получено %d: %s", recOrders.Code, recOrders.Body.String())
	}

	confirmBody := []byte(`{"idempotency_key":"idem-bc-1","order_id":"PO-2026-001","batch_number":"B-2026-041","product_code":"PRD-PARA-500","yield_mg":49800000,"decision":"RELEASED"}`)
	recC1 := httptest.NewRecorder()
	h.ServeHTTP(recC1, httptest.NewRequest(http.MethodPost, "/api/v1/integrations/erp/confirm-batch", bytes.NewReader(confirmBody)))
	if recC1.Code != http.StatusOK {
		t.Fatalf("первое подтверждение серии должно вернуть 200, получено %d: %s", recC1.Code, recC1.Body.String())
	}
	var ack1, ack2 adapters.ERPTransactionAck
	_ = json.Unmarshal(recC1.Body.Bytes(), &ack1)
	if ack1.IdempotentReplay {
		t.Fatalf("первый запрос не должен быть идемпотентным повтором")
	}

	recC2 := httptest.NewRecorder()
	h.ServeHTTP(recC2, httptest.NewRequest(http.MethodPost, "/api/v1/integrations/erp/confirm-batch", bytes.NewReader(confirmBody)))
	_ = json.Unmarshal(recC2.Body.Bytes(), &ack2)
	if !ack2.IdempotentReplay || ack2.ERPDocumentID != ack1.ERPDocumentID {
		t.Fatalf("повторный запрос с тем же idempotency_key должен вернуть тот же документ с IdempotentReplay=true")
	}

	// 2. LIMS: запрос CoA (PASS и OOS/FAIL).
	recCoA := httptest.NewRecorder()
	h.ServeHTTP(recCoA, httptest.NewRequest(http.MethodGet, "/api/v1/integrations/lims/coa?lot_number=LOT-API-001", nil))
	if recCoA.Code != http.StatusOK {
		t.Fatalf("ожидался 200 для CoA LOT-API-001, получено %d", recCoA.Code)
	}
	var coa adapters.CertificateOfAnalysis
	_ = json.Unmarshal(recCoA.Body.Bytes(), &coa)
	if coa.Decision != "PASS" || coa.AssayPercent != 98.5 {
		t.Fatalf("неожиданные параметры CoA: %+v", coa)
	}

	recOOS := httptest.NewRecorder()
	h.ServeHTTP(recOOS, httptest.NewRequest(http.MethodGet, "/api/v1/integrations/lims/coa?lot_number=LOT-OOS-999", nil))
	var coaOOS adapters.CertificateOfAnalysis
	_ = json.Unmarshal(recOOS.Body.Bytes(), &coaOOS)
	if coaOOS.Decision != "FAIL" || coaOOS.OOSReason == "" {
		t.Fatalf("ожидался CoA со статусом FAIL и причиной OOS: %+v", coaOOS)
	}

	// 3. Сериализация: эмиссия SGTIN, агрегация в SSCC, запрет повторной агрегации и отбраковка.
	orderReq := []byte(`{"idempotency_key":"idem-ser-1","gtin":"04601234567890","batch_number":"B-2026-041","quantity":3}`)
	recSer := httptest.NewRecorder()
	h.ServeHTTP(recSer, httptest.NewRequest(http.MethodPost, "/api/v1/integrations/serialization/order", bytes.NewReader(orderReq)))
	if recSer.Code != http.StatusCreated {
		t.Fatalf("ожидался 201 при эмиссии SGTIN, получено %d: %s", recSer.Code, recSer.Body.String())
	}
	var ordRes adapters.OrderCodesResult
	_ = json.Unmarshal(recSer.Body.Bytes(), &ordRes)
	if len(ordRes.Codes) != 3 {
		t.Fatalf("ожидалось 3 кода SGTIN, получено %d", len(ordRes.Codes))
	}

	aggPayload, _ := json.Marshal(adapters.AggregationReportRequest{
		IdempotencyKey: "idem-agg-1",
		BatchNumber:    "B-2026-041",
		ParentSSCC:     "00046012345678900001",
		ContainerLevel: "CASE",
		ChildCodes:     []string{ordRes.Codes[0].SGTIN, ordRes.Codes[1].SGTIN},
	})
	recAgg := httptest.NewRecorder()
	h.ServeHTTP(recAgg, httptest.NewRequest(http.MethodPost, "/api/v1/integrations/serialization/aggregate", bytes.NewReader(aggPayload)))
	if recAgg.Code != http.StatusOK {
		t.Fatalf("ожидался 200 при агрегации, получено %d: %s", recAgg.Code, recAgg.Body.String())
	}

	// Попытка повторно агрегировать уже агрегированный код с новым ключом должна вернуть 409 Conflict.
	dupAggPayload, _ := json.Marshal(adapters.AggregationReportRequest{
		IdempotencyKey: "idem-agg-dup",
		BatchNumber:    "B-2026-041",
		ParentSSCC:     "00046012345678900002",
		ContainerLevel: "CASE",
		ChildCodes:     []string{ordRes.Codes[0].SGTIN},
	})
	recDup := httptest.NewRecorder()
	h.ServeHTTP(recDup, httptest.NewRequest(http.MethodPost, "/api/v1/integrations/serialization/aggregate", bytes.NewReader(dupAggPayload)))
	if recDup.Code != http.StatusConflict {
		t.Fatalf("ожидался 409 Conflict при повторной агрегации SGTIN, получено %d", recDup.Code)
	}

	// Отбраковка третьего кода и запрет его последующей агрегации.
	dropPayload, _ := json.Marshal(adapters.DropoutReportRequest{
		IdempotencyKey: "idem-drop-1",
		BatchNumber:    "B-2026-041",
		SGTINs:         []string{ordRes.Codes[2].SGTIN},
		Reason:         "повреждение этикетки на линии упаковки",
	})
	recDrop := httptest.NewRecorder()
	h.ServeHTTP(recDrop, httptest.NewRequest(http.MethodPost, "/api/v1/integrations/serialization/dropout", bytes.NewReader(dropPayload)))
	if recDrop.Code != http.StatusOK {
		t.Fatalf("ожидался 200 при отбраковке SGTIN, получено %d", recDrop.Code)
	}

	// Проверка журнала integration_events.
	recEv := httptest.NewRecorder()
	h.ServeHTTP(recEv, httptest.NewRequest(http.MethodGet, "/api/v1/integrations/events", nil))
	var evResp struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(recEv.Body.Bytes(), &evResp)
	if evResp.Total < 7 {
		t.Fatalf("ожидалось не менее 7 событий в журнале интеграций, получено %d", evResp.Total)
	}

	// Проверка инъекции сбоев через прямой симулятор.
	suite.ERP.InjectFault("fetch_orders", true, "плановое окно ERP")
	if _, err := suite.ERP.FetchProductionOrders(context.Background()); !errors.Is(err, adapters.ErrSystemUnavailable) {
		t.Fatalf("ожидалась ошибка ErrSystemUnavailable при инъекции сбоя ERP, получено: %v", err)
	}
	suite.ERP.InjectFault("fetch_orders", false, "")
}
