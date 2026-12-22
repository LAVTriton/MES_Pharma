package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type pqClient struct {
	t       *testing.T
	baseURL string
	http    *http.Client
}

func (c *pqClient) req(method, path, token string, body any) (int, []byte) {
	c.t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			c.t.Fatalf("marshal %s %s: %v", method, path, err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, c.baseURL+path, rdr)
	if err != nil {
		c.t.Fatalf("new request %s %s: %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("do %s %s: %v", method, path, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("read body %s %s: %v", method, path, err)
	}
	return resp.StatusCode, data
}

func (c *pqClient) mustJSON(method, path, token string, body any, wantStatus int, out any) {
	c.t.Helper()
	code, data := c.req(method, path, token, body)
	if code != wantStatus {
		c.t.Fatalf("%s %s: получено HTTP %d (ожидалось %d): %s", method, path, code, wantStatus, string(data))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			c.t.Fatalf("unmarshal %s %s: %v (raw=%s)", method, path, err, string(data))
		}
	}
}

func (c *pqClient) login(login string) string {
	c.t.Helper()
	var resp struct {
		AccessJWT string `json:"access_jwt"`
	}
	c.mustJSON(http.MethodPost, "/api/v1/auth/dev-token", "", map[string]any{
		"login":      login,
		"fresh_auth": true,
	}, http.StatusOK, &resp)
	if resp.AccessJWT == "" {
		c.t.Fatalf("пустой JWT для %s", login)
	}
	return resp.AccessJWT
}

// TestStage5_PerformanceQualification выполняет сквозную квалификацию эксплуатации (PQ-01..PQ-05)
// на живом 6-контейнерном стенде Docker Compose (PostgreSQL + Device Gateway + Simulators + Integration Hub + MES Core + UI).
func TestStage5_PerformanceQualification(t *testing.T) {
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("MES_PQ_BASE_URL")), "/")
	if baseURL == "" {
		t.Skip("MES_PQ_BASE_URL не задан: сквозная квалификация PQ-01..PQ-05 выполняется против живого стенда Docker Compose")
	}
	dbURL := strings.TrimSpace(os.Getenv("MES_PQ_DB_URL"))
	if dbURL == "" {
		t.Fatal("MES_PQ_DB_URL обязателен при запуске PQ-01..PQ-05")
	}
	composeDir := strings.TrimSpace(os.Getenv("MES_PQ_COMPOSE_DIR"))
	if composeDir == "" {
		composeDir = "../../../deploy"
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("подключение к PostgreSQL для PQ: %v", err)
	}
	defer pool.Close()

	cli := &pqClient{
		t:       t,
		baseURL: baseURL,
		http:    &http.Client{Timeout: 20 * time.Second},
	}

	runTag := fmt.Sprintf("PQ%d", time.Now().UTC().Unix()%100000)

	t.Run("PQ-01_StandHealthAndIsolation", func(t *testing.T) {
		code, htmlBody := cli.req(http.MethodGet, "/", "", nil)
		if code != http.StatusOK || !strings.Contains(strings.ToLower(string(htmlBody)), "<!doctype html>") {
			t.Fatalf("UI index.html недоступен: HTTP %d", code)
		}

		var health struct {
			Status string `json:"status"`
			DB     string `json:"db"`
		}
		cli.mustJSON(http.MethodGet, "/healthz", "", nil, http.StatusOK, &health)
		if health.Status != "ok" || health.DB != "connected" {
			t.Fatalf("неожиданный ответ /healthz: %+v", health)
		}

		var ready struct {
			Status string `json:"status"`
			DB     string `json:"db"`
			Env    string `json:"env"`
		}
		cli.mustJSON(http.MethodGet, "/readyz", "", nil, http.StatusOK, &ready)
		if ready.Status != "ready" || ready.DB != "connected" {
			t.Fatalf("неожиданный ответ /readyz: %+v", ready)
		}

		cmd := exec.Command("docker", "inspect", "--format", "{{range .Config.Env}}{{println .}}{{end}}", "mes-pharma-device-gateway-1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("docker inspect device-gateway: %v (%s)", err, string(out))
		}
		if strings.Contains(string(out), "MES_DATABASE_URL") {
			t.Fatalf("нарушение изоляции: в device-gateway обнаружена MES_DATABASE_URL")
		}
		t.Logf("PQ-01 PASSED: UI HTTP 200, /healthz db=%s, /readyz env=%s, device-gateway изолирован от БД", health.DB, ready.Env)
	})

	opTok := cli.login("ivanov.op")
	supTok := cli.login("smirnova.sup")
	qaTok := cli.login("kuznetsov.qa")

	t.Run("PQ-02_AutonomousIntegrations", func(t *testing.T) {
		var status struct {
			Mode   string `json:"mode"`
			HubURL string `json:"hub_url"`
		}
		cli.mustJSON(http.MethodGet, "/api/v1/integrations/status", opTok, nil, http.StatusOK, &status)
		if status.Mode != "LIVE" || !strings.Contains(status.HubURL, "integration-hub") {
			t.Fatalf("неожиданный режим интеграций: %+v", status)
		}

		var erpOrders struct {
			Items []map[string]any `json:"items"`
		}
		cli.mustJSON(http.MethodGet, "/api/v1/integrations/erp/orders", opTok, nil, http.StatusOK, &erpOrders)
		if len(erpOrders.Items) == 0 {
			t.Fatal("ERP симулятор не вернул производственные заказы")
		}

		var coa struct {
			CoANumber    string  `json:"coa_number"`
			Decision     string  `json:"decision"`
			AssayPercent float64 `json:"assay_percent"`
		}
		cli.mustJSON(http.MethodGet, "/api/v1/integrations/lims/coa?lot_number=LOT-API-001", qaTok, nil, http.StatusOK, &coa)
		if coa.CoANumber == "" || coa.AssayPercent <= 0 {
			t.Fatalf("некорректный CoA из LIMS: %+v", coa)
		}

		var serOrder struct {
			OrderID string `json:"order_id"`
			Codes   []struct {
				SGTIN string `json:"sgtin"`
			} `json:"codes"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/integrations/serialization/order", supTok, map[string]any{
			"gtin":            "04601234567890",
			"batch_number":    "BATCH-" + runTag,
			"quantity":        5,
			"idempotency_key": "pq-ser-" + runTag,
			"correlation_id":  "corr-" + runTag,
		}, http.StatusCreated, &serOrder)
		if len(serOrder.Codes) != 5 {
			t.Fatalf("ожидалось 5 кодов SGTIN, получено %d", len(serOrder.Codes))
		}

		var evCount, codeCount int
		if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM mes.integration_events").Scan(&evCount); err != nil {
			t.Fatalf("подсчёт mes.integration_events: %v", err)
		}
		if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM mes.serialization_codes WHERE batch_number = $1", "BATCH-"+runTag).Scan(&codeCount); err != nil {
			t.Fatalf("подсчёт mes.serialization_codes: %v", err)
		}
		if evCount < 3 || codeCount != 5 {
			t.Fatalf("ожидались записи в PG: events=%d, codes=%d", evCount, codeCount)
		}
		t.Logf("PQ-02 PASSED: ERP orders=%d, LIMS CoA=%s (%.2f%%), SGTIN=%d, PG integration_events=%d",
			len(erpOrders.Items), coa.CoANumber, coa.AssayPercent, codeCount, evCount)
	})

	var (
		recipeID    string
		lotID       string
		huID        string
		batchNumber = "BATCH-" + runTag
	)
	t.Run("PQ-03_EquipmentMBRAndInventory", func(t *testing.T) {
		var createdRec struct {
			ID string `json:"id"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/recipes", supTok, map[string]any{
			"code":          "MBR-" + runTag,
			"product_code":  "PROD-PQ-100",
			"product_name":  "Таблетки PQ-Тест 100 мг",
			"dosage_form":   "Таблетки",
			"version_major": 1,
			"version_minor": 0,
			"blocks": []map[string]any{
				{
					"sequence":         1,
					"code":             "STEP-WEIGH-API",
					"type":             "WEIGH_AND_DISPENSE",
					"title":            "Взвешивание АФС (PQ, живые весы 125 г)",
					"material_code":    "API-" + runTag,
					"potency_adjusted": true,
					"potency_basis":    "AS_IS",
					"tolerance": map[string]any{
						"nominal_mg":        122500,
						"tolerance_pct":     2.0,
						"display_unit":      "g",
						"require_four_eyes": true,
					},
				},
				{
					"sequence":   2,
					"code":       "STEP-IPC-BLEND",
					"type":       "IN_PROCESS_CONTROL",
					"title":      "Контроль однородности смешивания (IPC)",
					"parameters": map[string]string{"temp_range_c": "18.0..25.0"},
				},
			},
		}, http.StatusCreated, &createdRec)
		recipeID = createdRec.ID

		cli.mustJSON(http.MethodPost, "/api/v1/recipes/"+recipeID+"/submit", supTok, map[string]any{}, http.StatusOK, nil)
		cli.mustJSON(http.MethodPost, "/api/v1/recipes/"+recipeID+"/approve", qaTok, map[string]any{
			"reason":           "Утверждение MBR для эксплуатационной квалификации PQ-03",
			"reauth_confirmed": true,
		}, http.StatusOK, nil)

		var createdLot struct {
			ID string `json:"id"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/inventory/lots", supTok, map[string]any{
			"material_code":   "API-" + runTag,
			"material_name":   "АФС PQ-Тест",
			"supplier_lot":    "SUP-" + runTag,
			"internal_lot":    "INT-" + runTag,
			"manufactured_at": time.Now().UTC().AddDate(0, -1, 0).Format(time.RFC3339),
			"expiry_date":     time.Now().UTC().AddDate(1, 0, 0).Format(time.RFC3339),
			"coa": map[string]any{
				"number":           "COA-" + runTag,
				"assay_percent":    98.0,
				"moisture_percent": 0.5,
				"potency_basis":    "AS_IS",
			},
		}, http.StatusCreated, &createdLot)
		lotID = createdLot.ID

		cli.mustJSON(http.MethodPost, "/api/v1/inventory/lots/"+lotID+"/quality-status", qaTok, map[string]any{
			"status":           "APPROVED",
			"reason":           "Выпуск партии сырья для PQ-03",
			"reauth_confirmed": true,
		}, http.StatusOK, nil)

		var createdHU struct {
			ID string `json:"id"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/inventory/hus", supTok, map[string]any{
			"hu_code":      "HU-" + runTag,
			"sscc":         "0034601234567" + runTag[2:],
			"gtin":         "04601234567890",
			"lot_id":       lotID,
			"quantity_mg":  500000,
			"storage_zone": "ZONE-A",
		}, http.StatusCreated, &createdHU)
		huID = createdHU.ID

		var fefo struct {
			Items []struct {
				HUID string `json:"hu_id"`
			} `json:"items"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/inventory/fefo-allocate", opTok, map[string]any{
			"material_code": "API-" + runTag,
			"required_mg":   125000,
		}, http.StatusOK, &fefo)
		if len(fefo.Items) == 0 || fefo.Items[0].HUID != huID {
			t.Fatalf("FEFO не выбрал ожидаемый HU %s: %+v", huID, fefo)
		}

		var perfSig struct {
			ID string `json:"id"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/esign/sign", opTok, map[string]any{
			"entity_type":      "line_clearance",
			"entity_id":        "SC-01:" + batchNumber,
			"meaning":          "PERFORMED_BY",
			"reason":           "Выполнена очистка весов SC-01 перед серией " + batchNumber,
			"payload":          "SC-01|" + batchNumber,
			"reauth_confirmed": true,
		}, http.StatusCreated, &perfSig)

		var verSig struct {
			ID string `json:"id"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/esign/cosign", supTok, map[string]any{
			"parent_signature_id": perfSig.ID,
			"meaning":             "VERIFIED_BY",
			"reason":              "Подтверждена чистота линии SC-01 перед серией " + batchNumber,
			"reauth_confirmed":    true,
		}, http.StatusCreated, &verSig)

		cli.mustJSON(http.MethodPost, "/api/v1/equipment/SC-01/line-clearance", opTok, map[string]any{
			"batch_number":           batchNumber,
			"performer_signature_id": perfSig.ID,
			"verifier_signature_id":  verSig.ID,
			"valid_hours":            24,
			"checklist": []map[string]any{
				{"code": "LC-1", "description": "Отсутствуют остатки предыдущей серии", "checked": true},
				{"code": "LC-2", "description": "Этикетки предыдущей серии удалены", "checked": true},
			},
		}, http.StatusCreated, nil)

		t.Logf("PQ-03 PASSED: MBR=%s APPROVED, Lot=%s APPROVED, HU=%s FEFO OK, LineClearance SC-01 -> %s",
			recipeID, lotID, huID, batchNumber)
	})

	var (
		batchID   string
		dossierID string
	)
	t.Run("PQ-04_WeighDispense_EBR_Dossier", func(t *testing.T) {
		var batch struct {
			ID string `json:"id"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/ebr/batches", supTok, map[string]any{
			"batch_number":         batchNumber,
			"recipe_id":            recipeID,
			"primary_equipment_id": "SC-01",
			"planned_size_mg":      122500,
		}, http.StatusCreated, &batch)
		batchID = batch.ID

		cli.mustJSON(http.MethodPost, "/api/v1/ebr/batches/"+batchID+"/start", opTok, map[string]any{}, http.StatusOK, nil)

		var disp struct {
			ID         string `json:"id"`
			NetMg      int64  `json:"net_mg"`
			RawFrame   string `json:"raw_frame"`
			LabelJobID string `json:"label_job_id"`
			ZPLLabel   string `json:"zpl_label"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/weigh-dispense/dispense", opTok, map[string]any{
			"batch_id":                  batchID,
			"batch_number":              batchNumber,
			"recipe_id":                 recipeID,
			"step_code":                 "STEP-WEIGH-API",
			"hu_id":                     huID,
			"scale_id":                  "SC-01",
			"printer_id":                "PR-01",
			"reason":                    "Навеска АФС на живых весах SC-01 (PQ-04)",
			"reauth_confirmed":          true,
			"verifier_jwt":              supTok,
			"verifier_reauth_confirmed": true,
		}, http.StatusCreated, &disp)
		if disp.NetMg != 125000 || disp.ZPLLabel == "" {
			t.Fatalf("неожиданный результат живого взвешивания: %+v", disp)
		}

		cli.mustJSON(http.MethodPost, "/api/v1/ebr/batches/"+batchID+"/steps", opTok, map[string]any{
			"step_code":                 "STEP-WEIGH-API",
			"equipment_id":              "SC-01",
			"notes":                     "Навеска АФС выполнена на живом стенде",
			"reason":                    "Выполнение шага взвешивания АФС (PQ-04)",
			"reauth_confirmed":          true,
			"verifier_jwt":              supTok,
			"verifier_reauth_confirmed": true,
		}, http.StatusCreated, nil)

		var step2Resp struct {
			Deviations []struct {
				ID       string `json:"id"`
				Severity string `json:"severity"`
			} `json:"deviations"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/ebr/batches/"+batchID+"/steps", opTok, map[string]any{
			"step_code":    "STEP-IPC-BLEND",
			"equipment_id": "SC-01",
			"ipc_inputs": []map[string]any{{
				"name":          "temp_c",
				"numeric_value": 28.5,
				"min":           18.0,
				"max":           25.0,
				"unit":          "C",
				"severity":      "MAJOR",
			}},
			"notes":            "Тест фиксации отклонения OOS в PQ-04",
			"reason":           "Контроль температуры смешивания IPC (PQ-04)",
			"reauth_confirmed": true,
		}, http.StatusCreated, &step2Resp)
		if len(step2Resp.Deviations) != 1 {
			t.Fatalf("ожидалось автоматическое отклонение по IPC OOS, получено %d", len(step2Resp.Deviations))
		}
		devID := step2Resp.Deviations[0].ID

		cli.mustJSON(http.MethodPost, "/api/v1/deviations/"+devID+"/resolve", qaTok, map[string]any{
			"capa_justification": "Кратковременный скачок температуры подтверждён, стабильность АФС не нарушена",
			"resolution_action":  "Корректировка уставки HVAC, серия допущена к выпуску",
			"reauth_confirmed":   true,
		}, http.StatusOK, nil)

		var rbe struct {
			ReadyForRelease bool `json:"ready_for_release"`
		}
		cli.mustJSON(http.MethodGet, "/api/v1/ebr/batches/"+batchID+"/rbe", qaTok, nil, http.StatusOK, &rbe)
		if !rbe.ReadyForRelease {
			t.Fatalf("RBE должен разрешить выпуск после закрытия отклонения: %+v", rbe)
		}

		cli.mustJSON(http.MethodPost, "/api/v1/ebr/batches/"+batchID+"/release", qaTok, map[string]any{
			"decision":         "RELEASED",
			"reason":           "Серия проверена по RBE, отклонение закрыто CAPA, разрешена к выпуску",
			"reauth_confirmed": true,
		}, http.StatusOK, nil)

		var dossier struct {
			ID            string `json:"id"`
			PayloadSHA256 string `json:"payload_sha256"`
			SignatureB64  string `json:"signature_b64"`
		}
		cli.mustJSON(http.MethodPost, "/api/v1/reports/batch-dossier", qaTok, map[string]any{
			"batch_id": batchID,
		}, http.StatusCreated, &dossier)
		dossierID = dossier.ID
		if dossierID == "" || dossier.SignatureB64 == "" {
			t.Fatalf("некорректное досье серии: %+v", dossier)
		}

		code, htmlDoc := cli.req(http.MethodGet, "/api/v1/reports/batch-dossier/"+dossierID+"/html", qaTok, nil)
		if code != http.StatusOK || !strings.Contains(string(htmlDoc), batchNumber) {
			t.Fatalf("печатный HTML досье недоступен: HTTP %d", code)
		}
		t.Logf("PQ-04 PASSED: Live scale net=%dmg (frame=%q), ZPL job=%s, Deviation=%s closed, Batch=%s RELEASED, Dossier=%s",
			disp.NetMg, strings.TrimSpace(disp.RawFrame), disp.LabelJobID, devID, batchID, dossierID)
	})

	t.Run("PQ-05_RestartPersistenceAndALCOAImmutability", func(t *testing.T) {
		cmd := exec.Command("docker", "compose", "restart", "mes-core")
		cmd.Dir = composeDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("docker compose restart mes-core: %v (%s)", err, string(out))
		}

		deadline := time.Now().Add(45 * time.Second)
		healthy := false
		for time.Now().Before(deadline) {
			code, body := cli.req(http.MethodGet, "/healthz", "", nil)
			if code == http.StatusOK && strings.Contains(string(body), "connected") {
				healthy = true
				break
			}
			time.Sleep(1 * time.Second)
		}
		if !healthy {
			t.Fatal("mes-core не восстановился после перезапуска в течение 45 секунд")
		}

		qaTok2 := cli.login("kuznetsov.qa")

		var verify struct {
			Valid             bool   `json:"valid"`
			CheckedRecords    int    `json:"checked_records"`
			HeadHash          string `json:"head_hash"`
			FailureReason     string `json:"failure_reason"`
			FirstCorruptedSeq int64  `json:"first_corrupted_seq"`
		}
		cli.mustJSON(http.MethodGet, "/api/v1/audit/verify", qaTok2, nil, http.StatusOK, &verify)
		if !verify.Valid || verify.CheckedRecords == 0 {
			t.Fatalf("нарушена криптографическая целостность audit_trail после перезапуска: %+v", verify)
		}

		var batchesResp struct {
			Items []struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			} `json:"items"`
		}
		cli.mustJSON(http.MethodGet, "/api/v1/ebr/batches", qaTok2, nil, http.StatusOK, &batchesResp)
		foundBatch := false
		for _, b := range batchesResp.Items {
			if b.ID == batchID && b.Status == "RELEASED" {
				foundBatch = true
				break
			}
		}
		if !foundBatch {
			t.Fatalf("серия %s (RELEASED) не восстановлена после перезапуска mes-core", batchID)
		}

		var dossiersResp struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		cli.mustJSON(http.MethodGet, "/api/v1/reports/batch-dossier", qaTok2, nil, http.StatusOK, &dossiersResp)
		foundDossier := false
		for _, d := range dossiersResp.Items {
			if d.ID == dossierID {
				foundDossier = true
				break
			}
		}
		if !foundDossier {
			t.Fatalf("досье серии %s не восстановлено после перезапуска mes-core", dossierID)
		}

		appendOnlyTables := []string{
			"mes.audit_trail",
			"mes.audit_anchor",
			"mes.electronic_signatures",
			"mes.equipment_elogbook",
			"mes.inventory_movements",
			"mes.dispense_records",
			"mes.ebr_step_records",
			"mes.batch_releases",
			"mes.integration_events",
			"mes.gmp_reports",
		}
		for _, tbl := range appendOnlyTables {
			if _, err := pool.Exec(ctx, "DELETE FROM "+tbl); err == nil {
				t.Fatalf("нарушение ALCOA+: DELETE разрешён на %s", tbl)
			}
			if _, err := pool.Exec(ctx, "TRUNCATE "+tbl); err == nil {
				t.Fatalf("нарушение ALCOA+: TRUNCATE разрешён на %s", tbl)
			}
		}
		if _, err := pool.Exec(ctx, "UPDATE mes.audit_trail SET reason = 'tampered' WHERE seq = 1"); err == nil {
			t.Fatal("нарушение ALCOA+: UPDATE разрешён на mes.audit_trail")
		}

		allTables := []string{
			"mes.audit_trail", "mes.audit_anchor", "mes.electronic_signatures",
			"mes.rooms", "mes.equipment", "mes.equipment_elogbook", "mes.line_clearances",
			"mes.mbr_recipes", "mes.material_lots", "mes.handling_units", "mes.inventory_movements",
			"mes.batch_orders", "mes.dispense_records", "mes.ebr_step_records", "mes.deviations",
			"mes.batch_releases", "mes.integration_events", "mes.serialization_codes", "mes.gmp_reports",
		}
		var counts []string
		for _, tbl := range allTables {
			var cnt int
			if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM "+tbl).Scan(&cnt); err != nil {
				t.Fatalf("COUNT %s: %v", tbl, err)
			}
			counts = append(counts, fmt.Sprintf("%s=%d", tbl, cnt))
		}
		t.Logf("PQ-05 PASSED: post-restart audit/verify valid=%v checked=%d head=%s; ALCOA+ immutable (10 append-only tables); PG rows: %s",
			verify.Valid, verify.CheckedRecords, verify.HeadHash[:16], strings.Join(counts, ", "))
	})
}
