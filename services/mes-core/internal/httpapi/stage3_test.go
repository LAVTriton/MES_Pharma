package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/config"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/ebr"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/weighdispense"
)

func TestStage3_EndToEndHTTPFlow(t *testing.T) {
	cfg := config.Config{
		Env:              "dev",
		CryptoProvider:   "ed25519",
		CryptoKeyVersion: "v1",
		OIDCIssuer:       "https://idp.mes.local",
		OIDCAudience:     "mes-core",
		ReAuthMaxAge:     5 * time.Minute,
	}
	deps, err := BuildDependencies(cfg)
	if err != nil {
		t.Fatalf("BuildDependencies: %v", err)
	}
	handler := NewRouter(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), deps)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	issueToken := func(login string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"login": login})
		resp, err := ts.Client().Post(ts.URL+"/api/v1/auth/dev-token", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("dev-token %s: %v", login, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("dev-token %s status=%d", login, resp.StatusCode)
		}
		var tok struct {
			AccessToken string `json:"access_jwt"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
			t.Fatalf("decode token: %v", err)
		}
		return tok.AccessToken
	}

	doJSON := func(method, path, token string, payload any) (*http.Response, []byte) {
		t.Helper()
		var rdr io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, ts.URL+path, rdr)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("Do %s %s: %v", method, path, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, raw
	}

	opTok := issueToken("ivanov.op")
	supTok := issueToken("smirnova.sup")
	qaTok := issueToken("kuznetsov.qa")
	admTok := issueToken("sokolov.adm")

	// 1. Получаем утверждённую рецептуру MBR-PAR-500 и первое одобренное тарное место HU-2026-0001.
	resp, raw := doJSON(http.MethodGet, "/api/v1/recipes", opTok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /recipes: %d %s", resp.StatusCode, string(raw))
	}
	var recList struct {
		Items []recipes.MasterRecipe `json:"items"`
	}
	_ = json.Unmarshal(raw, &recList)
	if len(recList.Items) == 0 {
		t.Fatal("ожидалась преднастроенная рецептура DEV")
	}
	mbrID := recList.Items[0].ID

	resp, raw = doJSON(http.MethodGet, "/api/v1/inventory/hus", opTok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /inventory/hus: %d %s", resp.StatusCode, string(raw))
	}
	var huList struct {
		Items []inventory.HandlingUnit `json:"items"`
	}
	_ = json.Unmarshal(raw, &huList)
	var huID string
	for _, h := range huList.Items {
		if h.HUCode == "HU-2026-0001" {
			huID = h.ID
			break
		}
	}
	if huID == "" {
		t.Fatal("не найдено HU-2026-0001 в DEV seed")
	}

	// 2. Администратор не имеет доступа к созданию серий и выпуску серий (Segregation of Duties).
	resp, _ = doJSON(http.MethodPost, "/api/v1/ebr/batches", admTok, ebr.CreateBatchRequest{
		BatchNumber: "BATCH-ADM-DENY", RecipeID: mbrID, PrimaryEquipmentID: "SC-01", PlannedSizeMg: 10_000_000,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("ожидался HTTP 403 для роли admin, получен %d", resp.StatusCode)
	}

	// 3. Создаём новую производственную серию из APPROVED MBR.
	batchNum := "BATCH-2026-E2E-01"
	resp, raw = doJSON(http.MethodPost, "/api/v1/ebr/batches", opTok, ebr.CreateBatchRequest{
		BatchNumber: batchNum, RecipeID: mbrID, PrimaryEquipmentID: "SC-01", PlannedSizeMg: 10_000_000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /ebr/batches: %d %s", resp.StatusCode, string(raw))
	}
	var batch ebr.BatchOrder
	_ = json.Unmarshal(raw, &batch)

	// 4. Запуск серии без Line Clearance должен блокироваться (409 Conflict).
	resp, _ = doJSON(http.MethodPost, "/api/v1/ebr/batches/"+batch.ID+"/start", opTok, ebr.StartBatchRequest{})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("ожидался HTTP 409 при запуске без Line Clearance, получен %d", resp.StatusCode)
	}

	// 5. Оформляем Hard-Gated Line Clearance с двойной ЭП («четыре глаза»).
	resp, raw = doJSON(http.MethodPost, "/api/v1/esign/sign", opTok, map[string]any{
		"entity_type": "line_clearance", "entity_id": "SC-01:" + batchNum,
		"meaning": "PERFORMED_BY", "reason": "Line Clearance E2E", "payload": "lc:" + batchNum, "reauth_confirmed": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("esign/sign LC: %d %s", resp.StatusCode, string(raw))
	}
	var perfSig struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &perfSig)

	resp, raw = doJSON(http.MethodPost, "/api/v1/esign/cosign", supTok, map[string]any{
		"parent_signature_id": perfSig.ID, "meaning": "VERIFIED_BY", "reason": "Контроль LC E2E", "reauth_confirmed": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("esign/cosign LC: %d %s", resp.StatusCode, string(raw))
	}
	var verSig struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &verSig)

	resp, raw = doJSON(http.MethodPost, "/api/v1/equipment/SC-01/line-clearance", opTok, equipment.LineClearanceRequest{
		BatchNumber: batchNum,
		Checklist: []equipment.ChecklistItem{
			{Code: "LC-1", Description: "Отсутствие остатков предыдущей серии", Checked: true},
		},
		PerformerSignatureID: perfSig.ID,
		VerifierSignatureID:  verSig.ID,
		ValidHours:           8,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("line-clearance: %d %s", resp.StatusCode, string(raw))
	}

	// 6. Запускаем серию -> IN_PROGRESS.
	resp, raw = doJSON(http.MethodPost, "/api/v1/ebr/batches/"+batch.ID+"/start", opTok, ebr.StartBatchRequest{Note: "Запуск E2E"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /start: %d %s", resp.StatusCode, string(raw))
	}

	// 7. Шаг 1 (LC-01): выполняем в eBR.
	resp, raw = doJSON(http.MethodPost, "/api/v1/ebr/batches/"+batch.ID+"/steps", opTok, httpExecuteStepRequest{
		StepCode: "LC-01", ReAuthConfirmed: true, Reason: "Подтверждение Line Clearance в eBR",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /steps LC-01: %d %s", resp.StatusCode, string(raw))
	}

	// 8. Шаг 2 (WD-API-01): задаём стабильное показание весов (Assay 98.5%, Moisture 0.4% -> ~10_193_057 мг) и выполняем дозирование с verifier_token!
	deps.SimDevices.SetReading("SC-01", weighdispense.ScaleReading{
		Stable: true, NetMg: 10_193_057, TareMg: 5000, Unit: "g",
	})
	resp, raw = doJSON(http.MethodPost, "/api/v1/weigh-dispense/dispense", opTok, httpDispenseRequest{
		BatchID: batch.ID, BatchNumber: batchNum, RecipeID: mbrID, StepCode: "WD-API-01",
		HUID: huID, ScaleID: "SC-01", PrinterID: "PR-01",
		ReAuthConfirmed: true, VerifierJWT: supTok, VerifierReAuthConfirmed: true,
		Reason: "Отвешивание АФС Парацетамол с контролем второго лица",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /weigh-dispense/dispense: %d %s", resp.StatusCode, string(raw))
	}

	// Проверяем GET /weigh-dispense/records
	resp, raw = doJSON(http.MethodGet, "/api/v1/weigh-dispense/records?batch_number="+batchNum, opTok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /weigh-dispense/records: %d %s", resp.StatusCode, string(raw))
	}

	// Подтверждаем шаг WD-API-01 в eBR (с verifier_token, так как RequireFourEyes=true).
	resp, raw = doJSON(http.MethodPost, "/api/v1/ebr/batches/"+batch.ID+"/steps", opTok, httpExecuteStepRequest{
		StepCode: "WD-API-01", ReAuthConfirmed: true, VerifierJWT: supTok, VerifierReAuthConfirmed: true,
		Reason: "Фиксация шага взвешивания в eBR",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /steps WD-API-01: %d %s", resp.StatusCode, string(raw))
	}

	// 9. Шаг 3 (LBL-01): имитируем OOS IPC-проверку (булево false при ожидаемом true) -> создаётся MAJOR Deviation.
	falseVal := false
	trueVal := true
	resp, raw = doJSON(http.MethodPost, "/api/v1/ebr/batches/"+batch.ID+"/steps", opTok, httpExecuteStepRequest{
		StepCode: "LBL-01",
		IPCInputs: []ebr.IPCInput{
			{Name: "Читаемость DataMatrix этикетки", BoolValue: &falseVal, ExpectedBool: &trueVal, Severity: ebr.SeverityMajor},
		},
		ReAuthConfirmed: true,
		Reason:          "Контроль этикетки",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /steps LBL-01: %d %s", resp.StatusCode, string(raw))
	}

	// 10. Проверяем GET /deviations и RBE (ReadyForRelease=false), блокировку выпуска QA.
	resp, raw = doJSON(http.MethodGet, "/api/v1/deviations?batch_id="+batch.ID, qaTok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /deviations: %d %s", resp.StatusCode, string(raw))
	}
	var devList struct {
		Items []ebr.Deviation `json:"items"`
	}
	_ = json.Unmarshal(raw, &devList)
	if len(devList.Items) != 1 {
		t.Fatalf("ожидалось 1 отклонение, получено %d", len(devList.Items))
	}

	resp, _ = doJSON(http.MethodPost, "/api/v1/ebr/batches/"+batch.ID+"/release", qaTok, ebr.ReleaseBatchRequest{
		Reason: "Попытка выпуска с открытым MAJOR отклонением", ReAuthConfirmed: true,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("ожидался HTTP 409 при открытом отклонении, получен %d", resp.StatusCode)
	}

	// 11. QA закрывает отклонение -> проверяет RBE -> выпускает серию с ЭП RELEASED_BY.
	resp, raw = doJSON(http.MethodPost, "/api/v1/deviations/"+devList.Items[0].ID+"/resolve", qaTok, ebr.ResolveDeviationRequest{
		CAPAJustification: "Выполнена повторная печать и верификация сканером DataMatrix (CAPA-E2E-01)",
		ResolutionAction:  "Повторная маркировка подтверждена ОКК",
		ReAuthConfirmed:   true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /deviations/resolve: %d %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSON(http.MethodGet, "/api/v1/ebr/batches/"+batch.ID+"/rbe", qaTok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /rbe: %d %s", resp.StatusCode, string(raw))
	}
	var rbe ebr.RBEReport
	_ = json.Unmarshal(raw, &rbe)
	if !rbe.ReadyForRelease || rbe.OpenBlockingDeviations != 0 {
		t.Fatalf("ожидался ReadyForRelease=true, получено: %+v", rbe)
	}

	resp, raw = doJSON(http.MethodPost, "/api/v1/ebr/batches/"+batch.ID+"/release", qaTok, ebr.ReleaseBatchRequest{
		Decision: ebr.BatchReleased, Reason: "Серия соответствует спецификации и GMP", ReAuthConfirmed: true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /release: %d %s", resp.StatusCode, string(raw))
	}
}

func TestStage3_NoSeedDataInProd(t *testing.T) {
	edProvKey := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" // 32 нулевых байта только для unit-теста инициализации
	cfg := config.Config{
		Env:              "prod",
		TLSCertFile:      "/tmp/cert.pem",
		TLSKeyFile:       "/tmp/key.pem",
		CryptoProvider:   "ed25519",
		CryptoKeyB64:     edProvKey,
		CryptoKeyVersion: "v1",
		OIDCIssuer:       "https://idp.mes.local",
		OIDCAudience:     "mes-core",
		ReAuthMaxAge:     2 * time.Minute,
	}
	deps, err := BuildDependencies(cfg)
	if err != nil {
		t.Fatalf("BuildDependencies prod: %v", err)
	}
	if len(deps.EBR.ListBatches(t.Context())) != 0 {
		t.Fatal("в среде PROD не должно быть преднастроенных серий eBR")
	}
	if len(deps.WeighDispense.ListRecords(t.Context(), "")) != 0 {
		t.Fatal("в среде PROD не должно быть преднастроенных записей Weigh & Dispense")
	}
	if deps.SimDevices != nil {
		t.Fatal("в среде PROD локальный эмулятор оборудования должен быть программно отключён")
	}
}
