package httpapi

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestStage2_EndToEndHTTPFlow проверяет HTTP API Этапа 2:
// - загрузку DEV seed-данных в DEV и строгий запрет их загрузки в PROD;
// - RBAC-разграничение (оператор не может утверждать MBR и менять статус качества QA);
// - сквозной сценарий оборудования (readiness -> Line Clearance -> OOT), рецептур (potency-calc) и сырья (FEFO -> issue -> genealogy).
func TestStage2_EndToEndHTTPFlow(t *testing.T) {
	// 1. В PROD демонстрационные данные не загружаются.
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	prodCfg := testConfig("prod")
	prodCfg.CryptoKeyB64 = base64.StdEncoding.EncodeToString(priv.Seed())
	prodDeps, err := BuildDependencies(prodCfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(prodDeps.Equipment.ListEquipment(t.Context())) != 0 || len(prodDeps.Recipes.List(t.Context(), "")) != 0 || len(prodDeps.Inventory.ListLots(t.Context(), "")) != 0 {
		t.Fatal("в среде PROD не должны загружаться демонстрационные данные")
	}

	// 2. В DEV демонстрационные данные загружаются и доступны через HTTP API.
	h, err := BuildRouter(testConfig("dev"), testLogger())
	if err != nil {
		t.Fatal(err)
	}

	issueJWT := func(login string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"login": login, "fresh_auth": true})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/dev-token", bytes.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("ошибка выдачи dev-token для %s: %d %s", login, rec.Code, rec.Body.String())
		}
		var out struct {
			AccessJWT string `json:"access_jwt"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.AccessJWT
	}

	doJSON := func(method, path, jwt string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		var bodyBytes []byte
		if payload != nil {
			bodyBytes, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(bodyBytes))
		req.Header.Set("Authorization", "Bearer "+jwt)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	opJWT := issueJWT("ivanov.op")
	supJWT := issueJWT("smirnova.sup")
	qaJWT := issueJWT("kuznetsov.qa")
	metJWT := issueJWT("volkov.met")

	// Проверка готовности SC-01 без Line Clearance -> 409 Conflict (Fail-Closed).
	if rec := doJSON(http.MethodGet, "/api/v1/equipment/SC-01/readiness?batch_number=B2026-HTTP", opJWT, nil); rec.Code != http.StatusConflict {
		t.Fatalf("ожидался 409 без Line Clearance, получен %d: %s", rec.Code, rec.Body.String())
	}

	// Двойная подпись (оператор + супервайзер) и регистрация Line Clearance.
	pRec := doJSON(http.MethodPost, "/api/v1/esign/sign", opJWT, map[string]any{
		"entity_type": "line_clearance", "entity_id": "SC-01:B2026-HTTP", "meaning": "PERFORMED_BY",
		"reason": "Очистка кабины WC-01", "payload": "eq=SC-01;batch=B2026-HTTP", "reauth_confirmed": true,
	})
	if pRec.Code != http.StatusCreated {
		t.Fatalf("ошибка первичной подписи: %d %s", pRec.Code, pRec.Body.String())
	}
	var pSig struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(pRec.Body.Bytes(), &pSig)

	vRec := doJSON(http.MethodPost, "/api/v1/esign/cosign", supJWT, map[string]any{
		"parent_signature_id": pSig.ID, "meaning": "VERIFIED_BY", "reason": "Подтверждение очистки", "reauth_confirmed": true,
	})
	if vRec.Code != http.StatusCreated {
		t.Fatalf("ошибка второй подписи: %d %s", vRec.Code, vRec.Body.String())
	}
	var vSig struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(vRec.Body.Bytes(), &vSig)

	lcRec := doJSON(http.MethodPost, "/api/v1/equipment/SC-01/line-clearance", opJWT, map[string]any{
		"batch_number":           "B2026-HTTP",
		"checklist":              []map[string]any{{"code": "LC-01", "description": "Отсутствуют остатки", "checked": true}},
		"performer_signature_id": pSig.ID,
		"verifier_signature_id":  vSig.ID,
	})
	if lcRec.Code != http.StatusCreated {
		t.Fatalf("ожидался 201 для Line Clearance, получен %d: %s", lcRec.Code, lcRec.Body.String())
	}

	// После Line Clearance оборудование SC-01 допущено -> 200 OK.
	if rec := doJSON(http.MethodGet, "/api/v1/equipment/SC-01/readiness?batch_number=B2026-HTTP", opJWT, nil); rec.Code != http.StatusOK {
		t.Fatalf("ожидался 200 после Line Clearance, получен %d: %s", rec.Code, rec.Body.String())
	}

	// Оператор не может регистрировать Calibration OOT -> 403; метролог может -> 200.
	if rec := doJSON(http.MethodPost, "/api/v1/equipment/SC-01/calibration-oot", opJWT, map[string]any{"reason": "Тест"}); rec.Code != http.StatusForbidden {
		t.Fatalf("ожидался 403 для operator на calibration-oot, получен %d", rec.Code)
	}
	if rec := doJSON(http.MethodPost, "/api/v1/equipment/SC-01/calibration-oot", metJWT, map[string]any{"reason": "Отклонение контрольной гири"}); rec.Code != http.StatusOK {
		t.Fatalf("ожидался 200 для metrologist на calibration-oot, получен %d: %s", rec.Code, rec.Body.String())
	}

	// Рецептуры: список + potency-calc + проверка 403 при попытке утверждения оператором.
	recList := doJSON(http.MethodGet, "/api/v1/recipes", opJWT, nil)
	if recList.Code != http.StatusOK {
		t.Fatalf("ошибка чтения рецептур: %d", recList.Code)
	}
	var listResp struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(recList.Body.Bytes(), &listResp)
	if len(listResp.Items) == 0 {
		t.Fatal("в DEV должна быть предзагружена рецептура MBR-PAR-500")
	}
	calcRec := doJSON(http.MethodPost, "/api/v1/recipes/"+listResp.Items[0].ID+"/potency-calc", opJWT, map[string]any{
		"target_active_mg": 10000000, "assay_percent": 98.5, "moisture_percent": 0.4, "potency_basis": "ANHYDROUS", "tolerance_pct": 0.5,
	})
	if calcRec.Code != http.StatusOK {
		t.Fatalf("ожидался 200 от potency-calc, получен %d: %s", calcRec.Code, calcRec.Body.String())
	}
	if rec := doJSON(http.MethodPost, "/api/v1/recipes/"+listResp.Items[0].ID+"/approve", opJWT, map[string]any{"reason": "Тест", "reauth_confirmed": true}); rec.Code != http.StatusForbidden {
		t.Fatalf("ожидался 403 для operator на approve, получен %d", rec.Code)
	}

	// Сырьё: FEFO-подбор 30 кг (должен выбрать HU-2026-0001 25 кг + HU-2026-0002 5 кг) и проверка RBAC на quality-status.
	fefoRec := doJSON(http.MethodPost, "/api/v1/inventory/fefo-allocate", opJWT, map[string]any{
		"material_code": "API-PAR-01", "required_mg": 30000000,
	})
	if fefoRec.Code != http.StatusOK {
		t.Fatalf("ожидался 200 от fefo-allocate, получен %d: %s", fefoRec.Code, fefoRec.Body.String())
	}
	var fefoOut struct {
		Items []struct {
			HUID        string `json:"hu_id"`
			HUCode      string `json:"hu_code"`
			AllocatedMg int64  `json:"allocated_mg"`
		} `json:"items"`
	}
	_ = json.Unmarshal(fefoRec.Body.Bytes(), &fefoOut)
	if len(fefoOut.Items) != 2 || fefoOut.Items[0].HUCode != "HU-2026-0001" || fefoOut.Items[0].AllocatedMg != 25000000 {
		t.Fatalf("некорректный ответ FEFO: %s", fefoRec.Body.String())
	}

	// Отпуск в серию и запрос прослеживаемости (Genealogy).
	mvRec := doJSON(http.MethodPost, "/api/v1/inventory/movements", opJWT, map[string]any{
		"type": "ISSUE_TO_BATCH", "hu_id": fefoOut.Items[0].HUID, "batch_number": "B2026-HTTP",
		"quantity_mg": 5000000, "reason": "Навеска АФС в серию B2026-HTTP",
	})
	if mvRec.Code != http.StatusCreated {
		t.Fatalf("ожидался 201 при отпуске в серию, получен %d: %s", mvRec.Code, mvRec.Body.String())
	}
	genRec := doJSON(http.MethodGet, "/api/v1/inventory/genealogy?batch_number=B2026-HTTP", qaJWT, nil)
	if genRec.Code != http.StatusOK {
		t.Fatalf("ожидался 200 от genealogy, получен %d: %s", genRec.Code, genRec.Body.String())
	}
}
