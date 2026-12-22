package httpapi_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/config"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/httpapi"
)

func issueDevTokenForStage4(t *testing.T, handler http.Handler, login string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"login": login, "fresh_auth": true})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/dev-token", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("не удалось получить dev-token для %s: HTTP %d: %s", login, rec.Code, rec.Body.String())
	}
	var resp struct {
		AccessJWT string `json:"access_jwt"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp.AccessJWT
}

// TestStage4_EndToEndHTTPFlow проверяет сквозной HTTP-контур Этапа 4:
// интеграции ERP / LIMS / «Честный ЗНАК», регламентная отчётность GMP (eBR-досье, HTML, прослеживаемость,
// отклонения, верифицированный audit_trail) и PROD-изоляцию симуляторов.
func TestStage4_EndToEndHTTPFlow(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{
		Env:              "dev",
		CryptoProvider:   "ed25519",
		CryptoKeyVersion: "v1",
		OIDCIssuer:       "https://idp.mes.local",
		OIDCAudience:     "mes-core",
		ReAuthMaxAge:     120 * time.Second,
	}
	handler, err := httpapi.BuildRouter(cfg, logger)
	if err != nil {
		t.Fatalf("ошибка BuildRouter: %v", err)
	}

	qaJWT := issueDevTokenForStage4(t, handler, "kuznetsov.qa")
	adminJWT := issueDevTokenForStage4(t, handler, "sokolov.adm")

	call := func(method, path, jwt string, payload any) *httptest.ResponseRecorder {
		var body io.Reader
		if payload != nil {
			raw, _ := json.Marshal(payload)
			body = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, body)
		if jwt != "" {
			req.Header.Set("Authorization", "Bearer "+jwt)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Статус интеграций (SIMULATOR в DEV) и заказы ERP.
	if rec := call(http.MethodGet, "/api/v1/integrations/status", qaJWT, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SIMULATOR") {
		t.Fatalf("неожиданный статус интеграций: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, "/api/v1/integrations/erp/orders", qaJWT, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "PO-2026-001") {
		t.Fatalf("неожиданные заказы ERP: HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// Проверка RBAC Segregation of Duties: admin не имеет прав integrations:sync.
	if rec := call(http.MethodPost, "/api/v1/integrations/erp/confirm-batch", adminJWT, map[string]any{
		"idempotency_key": "admin-denied", "order_id": "PO-2026-001", "batch_number": "B-2026-041", "yield_mg": 1000,
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("admin не должен иметь права integrations:sync, получено HTTP %d", rec.Code)
	}

	// Подтверждение выпуска серии в ERP от имени QA.
	if rec := call(http.MethodPost, "/api/v1/integrations/erp/confirm-batch", qaJWT, map[string]any{
		"idempotency_key": "e2e-bc-1", "order_id": "PO-2026-001", "batch_number": "B-2026-041", "product_code": "PRD-PARA-500", "yield_mg": 49500000, "decision": "RELEASED",
	}); rec.Code != http.StatusOK {
		t.Fatalf("ошибка подтверждения выпуска в ERP: HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// 2. LIMS: заявка на пробу и получение CoA (PASS + OOS).
	if rec := call(http.MethodPost, "/api/v1/integrations/lims/coa", qaJWT, map[string]any{
		"idempotency_key": "e2e-smp-1", "sample_code": "SMP-01", "batch_number": "B-2026-041", "lot_number": "LOT-API-001", "material_code": "API-PARA", "analysis_type": "ASSAY",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("ошибка заявки пробы LIMS: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, "/api/v1/integrations/lims/coa?lot_number=LOT-OOS-999", qaJWT, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "FAIL") {
		t.Fatalf("ожидался CoA OOS/FAIL: HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Сериализация: эмиссия SGTIN и агрегация в SSCC.
	serRec := call(http.MethodPost, "/api/v1/integrations/serialization/order", qaJWT, map[string]any{
		"idempotency_key": "e2e-ser-1", "gtin": "04601234567890", "batch_number": "B-2026-041", "quantity": 2,
	})
	if serRec.Code != http.StatusCreated {
		t.Fatalf("ошибка эмиссии SGTIN: HTTP %d: %s", serRec.Code, serRec.Body.String())
	}
	var serResp struct {
		Codes []struct {
			SGTIN string `json:"sgtin"`
		} `json:"codes"`
	}
	_ = json.Unmarshal(serRec.Body.Bytes(), &serResp)
	if len(serResp.Codes) != 2 {
		t.Fatalf("ожидалось 2 кода SGTIN, получено %d", len(serResp.Codes))
	}
	if rec := call(http.MethodPost, "/api/v1/integrations/serialization/aggregate", qaJWT, map[string]any{
		"idempotency_key": "e2e-agg-1", "batch_number": "B-2026-041", "parent_sscc": "00046012345678900099", "container_level": "CASE",
		"child_codes": []string{serResp.Codes[0].SGTIN, serResp.Codes[1].SGTIN},
	}); rec.Code != http.StatusOK {
		t.Fatalf("ошибка агрегации SGTIN: HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Регламентная отчётность GMP: генерация досье по предзаполненной серии DEV, HTML, прослеживаемость, отклонения, аудит.
	batchesRec := call(http.MethodGet, "/api/v1/ebr/batches", qaJWT, nil)
	var batchesResp struct {
		Items []struct {
			ID          string `json:"id"`
			BatchNumber string `json:"batch_number"`
		} `json:"items"`
	}
	_ = json.Unmarshal(batchesRec.Body.Bytes(), &batchesResp)
	if len(batchesResp.Items) == 0 {
		t.Fatalf("в DEV-среде должна присутствовать предзаполненная серия eBR")
	}
	batchID := batchesResp.Items[0].ID

	dosRec := call(http.MethodPost, "/api/v1/reports/batch-dossier", qaJWT, map[string]string{"batch_id": batchID})
	if dosRec.Code != http.StatusCreated {
		t.Fatalf("ошибка генерации досье eBR: HTTP %d: %s", dosRec.Code, dosRec.Body.String())
	}
	var dosResp struct {
		ID            string `json:"id"`
		PayloadSHA256 string `json:"payload_sha256"`
	}
	_ = json.Unmarshal(dosRec.Body.Bytes(), &dosResp)
	if dosResp.ID == "" || dosResp.PayloadSHA256 == "" {
		t.Fatalf("досье должно содержать id и payload_sha256")
	}

	htmlRec := call(http.MethodGet, "/api/v1/reports/batch-dossier/"+dosResp.ID+"/html", qaJWT, nil)
	if htmlRec.Code != http.StatusOK || !strings.Contains(htmlRec.Body.String(), dosResp.PayloadSHA256) {
		t.Fatalf("ошибка печатной HTML-формы досье: HTTP %d", htmlRec.Code)
	}

	if rec := call(http.MethodGet, "/api/v1/reports/genealogy?batch_number="+batchesResp.Items[0].BatchNumber, qaJWT, nil); rec.Code != http.StatusOK {
		t.Fatalf("ошибка отчёта прослеживаемости: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, "/api/v1/reports/deviations?batch_id="+batchID, qaJWT, nil); rec.Code != http.StatusOK {
		t.Fatalf("ошибка отчёта отклонений: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, "/api/v1/reports/audit-export", qaJWT, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":true`) {
		t.Fatalf("ошибка верифицированного экспорта audit_trail: HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Проверка PROD-изоляции: в PROD режим SIMULATOR запрещён.
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	prodCfg := config.Config{
		Env:              "prod",
		CryptoProvider:   "ed25519",
		CryptoKeyB64:     base64.StdEncoding.EncodeToString(priv),
		CryptoKeyVersion: "v1",
		OIDCIssuer:       "https://idp.mes.local",
		OIDCAudience:     "mes-core",
		ReAuthMaxAge:     120 * time.Second,
		IntegrationMode:  "SIMULATOR",
	}
	if _, err := httpapi.BuildRouter(prodCfg, logger); err == nil {
		t.Fatalf("BuildRouter в PROD обязан отклонять IntegrationMode=SIMULATOR")
	}
}
