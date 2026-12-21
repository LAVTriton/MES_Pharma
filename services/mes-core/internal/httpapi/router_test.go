package httpapi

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
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/config"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testConfig(env string) config.Config {
	return config.Config{
		Env:              env,
		CryptoProvider:   "ed25519",
		CryptoKeyVersion: "v1",
		OIDCIssuer:       "https://idp.mes.local",
		OIDCAudience:     "mes-core",
		ReAuthMaxAge:     120 * time.Second,
	}
}

func TestHealthzAndSecurityHeaders(t *testing.T) {
	h, err := BuildRouter(testConfig("test"), testLogger())
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ожидался код 200, получен %d", rec.Code)
	}
	for _, k := range []string{"Content-Security-Policy", "X-Frame-Options", "Strict-Transport-Security", "X-Content-Type-Options"} {
		if rec.Header().Get(k) == "" {
			t.Errorf("отсутствует заголовок безопасности %s", k)
		}
	}
}

// TestOQ03_DevEndpointsDisabledInProd проверяет, что в среде PROD маршрут /api/v1/auth/dev-token недоступен.
func TestOQ03_DevEndpointsDisabledInProd(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig("prod")
	cfg.CryptoKeyB64 = base64.StdEncoding.EncodeToString(priv.Seed())
	h, err := BuildRouter(cfg, testLogger())
	if err != nil {
		t.Fatalf("ошибка сборки PROD-маршрутизатора: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/dev-token", bytes.NewBufferString(`{"login":"ivanov.op"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("ожидался 404 для dev-token в PROD, получен %d", rec.Code)
	}
}

// TestOQ01_OQ04_EndToEndSecurityFlow проверяет полный цикл HTTP API Этапа 1:
// аутентификация, RBAC, первичная подпись, отказ самоподписания (4 глаза), второе подписание и проверка audit_trail.
func TestOQ01_OQ04_EndToEndSecurityFlow(t *testing.T) {
	h, err := BuildRouter(testConfig("test"), testLogger())
	if err != nil {
		t.Fatal(err)
	}

	issueJWT := func(login string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"login": login, "fresh_auth": true})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/dev-token", bytes.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("ошибка выдачи dev-token для %s: status=%d body=%s", login, rec.Code, rec.Body.String())
		}
		var out struct {
			AccessJWT string `json:"access_jwt"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.AccessJWT
	}

	opJWT := issueJWT("ivanov.op")
	supJWT := issueJWT("smirnova.sup")

	// 1. Проверка /api/v1/auth/me.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+opJWT)
	meRec := httptest.NewRecorder()
	h.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("ожидался 200 от /api/v1/auth/me, получен %d", meRec.Code)
	}

	// 2. Оператор не может вызывать /api/v1/audit/verify (403).
	opVerifyReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit/verify", nil)
	opVerifyReq.Header.Set("Authorization", "Bearer "+opJWT)
	opVerifyRec := httptest.NewRecorder()
	h.ServeHTTP(opVerifyRec, opVerifyReq)
	if opVerifyRec.Code != http.StatusForbidden {
		t.Fatalf("ожидался 403 для оператора на /api/v1/audit/verify, получен %d", opVerifyRec.Code)
	}

	// 3. Оператор выполняет первичную электронную подпись.
	signPayload := `{"entity_type":"weigh_step","entity_id":"WD-101","meaning":"PERFORMED_BY","reason":"Взвешивание АФС завершено","payload":"net=12.400kg","reauth_confirmed":true}`
	signReq := httptest.NewRequest(http.MethodPost, "/api/v1/esign/sign", bytes.NewBufferString(signPayload))
	signReq.Header.Set("Authorization", "Bearer "+opJWT)
	signRec := httptest.NewRecorder()
	h.ServeHTTP(signRec, signReq)
	if signRec.Code != http.StatusCreated {
		t.Fatalf("ожидался 201 от /api/v1/esign/sign, получен %d: %s", signRec.Code, signRec.Body.String())
	}
	var firstSig struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(signRec.Body.Bytes(), &firstSig); err != nil {
		t.Fatal(err)
	}

	// 4. Контролёр выполняет первичную подпись и пытается подписать сам себя вторым лицом (403 FOUR_EYES_VIOLATION).
	supSignReq := httptest.NewRequest(http.MethodPost, "/api/v1/esign/sign", bytes.NewBufferString(signPayload))
	supSignReq.Header.Set("Authorization", "Bearer "+supJWT)
	supSignRec := httptest.NewRecorder()
	h.ServeHTTP(supSignRec, supSignReq)
	if supSignRec.Code != http.StatusCreated {
		t.Fatalf("ожидался 201, получен %d", supSignRec.Code)
	}
	var supFirstSig struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(supSignRec.Body.Bytes(), &supFirstSig)

	selfCosignBody, _ := json.Marshal(map[string]any{
		"parent_signature_id": supFirstSig.ID,
		"meaning":             "VERIFIED_BY",
		"reason":              "Самоподписание",
		"reauth_confirmed":    true,
	})
	selfCosignReq := httptest.NewRequest(http.MethodPost, "/api/v1/esign/cosign", bytes.NewReader(selfCosignBody))
	selfCosignReq.Header.Set("Authorization", "Bearer "+supJWT)
	selfCosignRec := httptest.NewRecorder()
	h.ServeHTTP(selfCosignRec, selfCosignReq)
	if selfCosignRec.Code != http.StatusForbidden {
		t.Fatalf("ожидался 403 при самоподписании, получен %d: %s", selfCosignRec.Code, selfCosignRec.Body.String())
	}

	// 5. Контролёр успешно подписывает вторым лицом запись оператора.
	cosignBody, _ := json.Marshal(map[string]any{
		"parent_signature_id": firstSig.ID,
		"meaning":             "VERIFIED_BY",
		"reason":              "Контроль навески выполнен",
		"reauth_confirmed":    true,
	})
	cosignReq := httptest.NewRequest(http.MethodPost, "/api/v1/esign/cosign", bytes.NewReader(cosignBody))
	cosignReq.Header.Set("Authorization", "Bearer "+supJWT)
	cosignRec := httptest.NewRecorder()
	h.ServeHTTP(cosignRec, cosignReq)
	if cosignRec.Code != http.StatusCreated {
		t.Fatalf("ожидался 201 от /api/v1/esign/cosign, получен %d: %s", cosignRec.Code, cosignRec.Body.String())
	}

	// 6. Контролёр проверяет целостность всей цепочки audit_trail.
	verifyReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit/verify", nil)
	verifyReq.Header.Set("Authorization", "Bearer "+supJWT)
	verifyRec := httptest.NewRecorder()
	h.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("ожидался 200 от /api/v1/audit/verify, получен %d", verifyRec.Code)
	}
	var report struct {
		Valid          bool `json:"valid"`
		CheckedRecords int  `json:"checked_records"`
	}
	if err := json.Unmarshal(verifyRec.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if !report.Valid || report.CheckedRecords < 4 {
		t.Fatalf("ожидалась валидная цепочка аудита (>=4 записей), получено: %+v", report)
	}
}
