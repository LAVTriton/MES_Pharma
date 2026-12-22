package weighdispense

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
)

type wdFixture struct {
	now      time.Time
	audit    *audit.Service
	esign    *esign.Service
	eq       *equipment.Service
	rec      *recipes.Service
	inv      *inventory.Service
	sim      *SimulatedDeviceClient
	svc      *Service
	op       auth.Principal
	sup      auth.Principal
	qa       auth.Principal
	metro    auth.Principal
	recipeID string
	huAPI    string
	huExc    string
	scaleID  string
}

func newWDFixture(t *testing.T, batchNumber string) *wdFixture {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	prov, err := crypto.NewEphemeralEd25519Provider("v1")
	if err != nil {
		t.Fatalf("NewEd25519Provider: %v", err)
	}
	auditSvc, err := audit.NewService(audit.NewMemoryRepository(), prov, nil)
	if err != nil {
		t.Fatalf("audit.NewService: %v", err)
	}
	esignSvc, err := esign.NewService(prov, auditSvc, nil, 5*time.Minute)
	if err != nil {
		t.Fatalf("esign.NewService: %v", err)
	}
	eqSvc, err := equipment.NewService(auditSvc, esignSvc)
	if err != nil {
		t.Fatalf("equipment.NewService: %v", err)
	}
	eqSvc.SetClock(func() time.Time { return now })

	recSvc, err := recipes.NewService(auditSvc, esignSvc)
	if err != nil {
		t.Fatalf("recipes.NewService: %v", err)
	}
	invSvc, err := inventory.NewService(auditSvc, esignSvc)
	if err != nil {
		t.Fatalf("inventory.NewService: %v", err)
	}
	invSvc.SetClock(func() time.Time { return now })

	sim := NewSimulatedDeviceClient()
	wdSvc, err := NewService(auditSvc, esignSvc, eqSvc, recSvc, invSvc, sim, sim)
	if err != nil {
		t.Fatalf("weighdispense.NewService: %v", err)
	}
	wdSvc.SetClock(func() time.Time { return now })

	op := auth.Principal{ID: "op-1", Login: "ivanov.op", FullName: "Иванов И.И.", Roles: []auth.Role{auth.RoleOperator}, AuthTime: now, TerminalID: "TERM-WD-1", ClientIP: "127.0.0.1"}
	sup := auth.Principal{ID: "sup-1", Login: "smirnova.sup", FullName: "Смирнова Е.В.", Roles: []auth.Role{auth.RoleSupervisor}, AuthTime: now, TerminalID: "TERM-WD-1", ClientIP: "127.0.0.1"}
	qa := auth.Principal{ID: "qa-1", Login: "kuznetsov.qa", FullName: "Кузнецов Д.С.", Roles: []auth.Role{auth.RoleQA}, AuthTime: now, TerminalID: "TERM-QA-1", ClientIP: "127.0.0.1"}
	metro := auth.Principal{ID: "met-1", Login: "volkov.met", FullName: "Волков И.Н.", Roles: []auth.Role{auth.RoleMetrologist}, AuthTime: now, TerminalID: "TERM-MET-1", ClientIP: "127.0.0.1"}

	cht := now.Add(24 * time.Hour)
	lastCal := now.Add(-15 * 24 * time.Hour)
	calDue := now.Add(90 * 24 * time.Hour)

	if _, err := eqSvc.CreateRoom(ctx, metro, equipment.CreateRoomRequest{
		ID: "WC-01", SiteCode: "SITE-1", AreaCode: "DISP", Code: "WC-01",
		Name: "Весовая кабина №1", CleanClass: "D", Status: equipment.StatusClean, CleanHoldUntil: &cht,
	}); err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	if _, err := eqSvc.CreateEquipment(ctx, metro, equipment.CreateEquipmentRequest{
		ID: "SC-01", RoomID: "WC-01", Code: "SC-01", Name: "Весы Sartorius Cubis II",
		Kind: "SCALE", Status: equipment.StatusClean, CleanHoldUntil: &cht,
		LastCalibrationAt: &lastCal, CalibrationDueAt: &calDue,
	}); err != nil {
		t.Fatalf("CreateEquipment: %v", err)
	}
	lcPerfSig, err := esignSvc.Sign(ctx, op, esign.SignRequest{
		EntityType: "line_clearance", EntityID: "SC-01:" + batchNumber,
		Meaning: esign.MeaningPerformedBy, Reason: "Line Clearance перед серией",
		Payload: "lc:" + batchNumber, ReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatalf("LC performer sign: %v", err)
	}
	lcVerSig, err := esignSvc.Cosign(ctx, sup, esign.CosignRequest{
		ParentSignatureID: lcPerfSig.ID, Meaning: esign.MeaningVerifiedBy,
		Reason: "Контроль Line Clearance", ReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatalf("LC verifier cosign: %v", err)
	}
	if _, err := eqSvc.RecordLineClearance(ctx, op, "SC-01", equipment.LineClearanceRequest{
		BatchNumber: batchNumber,
		Checklist: []equipment.ChecklistItem{
			{Code: "LC-1", Description: "Отсутствие остатков предыдущей серии", Checked: true},
			{Code: "LC-2", Description: "Проверка чистоты и поверки весов", Checked: true},
		},
		PerformerSignatureID: lcPerfSig.ID,
		VerifierSignatureID:  lcVerSig.ID,
		ValidHours:           8,
	}); err != nil {
		t.Fatalf("RecordLineClearance: %v", err)
	}

	mbr, err := recSvc.Create(ctx, sup, recipes.CreateRecipeRequest{
		Code: "MBR-PARA-500", ProductCode: "PROD-PARA-500", ProductName: "Парацетамол 500 мг",
		DosageForm: "Таблетки", VersionMajor: 1, VersionMinor: 0,
		Blocks: []recipes.BuildingBlock{
			{
				Sequence: 1, Code: "WD-API", Type: recipes.BlockWeighAndDispense,
				Title: "Дозирование АФС Парацетамол", MaterialCode: "MAT-PARA-API",
				PotencyAdjusted: true, PotencyBasis: "ANHYDROUS",
				Tolerance: recipes.ToleranceSpec{NominalMg: 100000, TolerancePct: 1.0, DisplayUnit: "g", RequireFourEyes: true},
			},
			{
				Sequence: 2, Code: "WD-EXC", Type: recipes.BlockWeighAndDispense,
				Title: "Дозирование вспомогательного вещества МКЦ", MaterialCode: "MAT-MCC-102",
				PotencyAdjusted: false,
				Tolerance:       recipes.ToleranceSpec{NominalMg: 50000, TolerancePct: 2.0, DisplayUnit: "g", RequireFourEyes: false},
			},
		},
	})
	if err != nil {
		t.Fatalf("Create MBR: %v", err)
	}
	if _, err := recSvc.SubmitForReview(ctx, sup, mbr.ID, "На утверждение QA"); err != nil {
		t.Fatalf("SubmitForReview: %v", err)
	}
	if _, err := recSvc.Approve(ctx, qa, mbr.ID, recipes.ApproveRequest{Reason: "Утверждено QA", ReAuthConfirmed: true}); err != nil {
		t.Fatalf("Approve MBR: %v", err)
	}

	// Партия АФС (Assay 98.5%, Moisture 0.5% -> effective potency = 0.985 * 0.995 = 0.980075 -> compensated = 102033 mg)
	lotAPI, err := invSvc.CreateLot(ctx, sup, inventory.CreateLotRequest{
		MaterialCode: "MAT-PARA-API", MaterialName: "Парацетамол субстанция",
		SupplierLot: "SUP-API-1", InternalLot: "LOT-API-001",
		CoA:            inventory.CoA{AssayPercent: 98.5, MoisturePercent: 0.5, Number: "COA-API-1", PotencyBasis: "ANHYDROUS"},
		ManufacturedAt: now.Add(-30 * 24 * time.Hour), ExpiryDate: now.Add(365 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateLot API: %v", err)
	}
	if _, err := invSvc.ChangeQualityStatus(ctx, qa, lotAPI.ID, inventory.ChangeQualityStatusRequest{
		Status: inventory.StatusApproved, Reason: "Соответствует CoA", ReAuthConfirmed: true,
	}); err != nil {
		t.Fatalf("Approve lot API: %v", err)
	}
	huAPI, err := invSvc.CreateHU(ctx, sup, inventory.CreateHURequest{
		HUCode: "HU-API-01", SSCC: "346070123456789010", LotID: lotAPI.ID,
		QuantityMg: 500000, StorageZone: "DISP-A1",
	})
	if err != nil {
		t.Fatalf("CreateHU API: %v", err)
	}

	// Партия вспомогательного вещества
	lotExc, err := invSvc.CreateLot(ctx, sup, inventory.CreateLotRequest{
		MaterialCode: "MAT-MCC-102", MaterialName: "МКЦ-102",
		SupplierLot: "SUP-MCC-1", InternalLot: "LOT-MCC-001",
		CoA:            inventory.CoA{AssayPercent: 100.0, MoisturePercent: 0.0, Number: "COA-MCC-1", PotencyBasis: "AS_IS"},
		ManufacturedAt: now.Add(-20 * 24 * time.Hour), ExpiryDate: now.Add(300 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateLot EXC: %v", err)
	}
	if _, err := invSvc.ChangeQualityStatus(ctx, qa, lotExc.ID, inventory.ChangeQualityStatusRequest{
		Status: inventory.StatusApproved, Reason: "Соответствует CoA", ReAuthConfirmed: true,
	}); err != nil {
		t.Fatalf("Approve lot EXC: %v", err)
	}
	huExc, err := invSvc.CreateHU(ctx, sup, inventory.CreateHURequest{
		HUCode: "HU-MCC-01", LotID: lotExc.ID, QuantityMg: 200000, StorageZone: "DISP-A2",
	})
	if err != nil {
		t.Fatalf("CreateHU EXC: %v", err)
	}

	return &wdFixture{
		now: now, audit: auditSvc, esign: esignSvc, eq: eqSvc, rec: recSvc, inv: invSvc,
		sim: sim, svc: wdSvc, op: op, sup: sup, qa: qa, metro: metro,
		recipeID: mbr.ID, huAPI: huAPI.ID, huExc: huExc.ID, scaleID: "SC-01",
	}
}

// OQ-16: допуски взвешивания, блокировка нестабильного веса и просроченной поверки, списание в inventory и печать ZPL.
func TestOQ16_WeighDispenseToleranceUnstableCalibrationAndZPL(t *testing.T) {
	ctx := context.Background()
	batch := "BATCH-2026-OQ16"
	f := newWDFixture(t, batch)

	// 1. Нестабильное показание весов должно отклоняться (Fail-Closed).
	f.sim.SetReading("SC-01", ScaleReading{Stable: false, NetMg: 50000, TareMg: 500, Unit: "g"})
	if _, err := f.svc.Dispense(ctx, f.op, DispenseRequest{
		BatchNumber: batch, RecipeID: f.recipeID, StepCode: "WD-EXC",
		HUID: f.huExc, ScaleID: "SC-01", ReAuthConfirmed: true,
	}); !errors.Is(err, ErrUnstableReading) {
		t.Fatalf("ожидалась ошибка ErrUnstableReading, получено: %v", err)
	}

	// 2. Показание вне допуска [49000..51000] мг должно отклоняться.
	f.sim.SetReading("SC-01", ScaleReading{Stable: true, NetMg: 53000, TareMg: 500, Unit: "g"})
	if _, err := f.svc.Dispense(ctx, f.op, DispenseRequest{
		BatchNumber: batch, RecipeID: f.recipeID, StepCode: "WD-EXC",
		HUID: f.huExc, ScaleID: "SC-01", ReAuthConfirmed: true,
	}); !errors.Is(err, ErrOutOfTolerance) {
		t.Fatalf("ожидалась ошибка ErrOutOfTolerance, получено: %v", err)
	}

	// 3. Корректная стабильная навеска в допуске -> списание сырья и генерация ZPL.
	f.sim.SetReading("SC-01", ScaleReading{Stable: true, NetMg: 50200, TareMg: 500, Unit: "g"})
	rec, err := f.svc.Dispense(ctx, f.op, DispenseRequest{
		BatchNumber: batch, RecipeID: f.recipeID, StepCode: "WD-EXC",
		HUID: f.huExc, ScaleID: "SC-01", ReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatalf("неожиданная ошибка дозирования: %v", err)
	}
	if rec.NetMg != 50200 || rec.InventoryMovementSeq == 0 || !strings.Contains(rec.ZPLLabel, batch) || !strings.Contains(rec.ZPLLabel, "MAT-MCC-102") {
		t.Fatalf("некорректная запись дозирования: %+v", rec)
	}
	huAfter, err := f.inv.GetHU(ctx, f.huExc)
	if err != nil || huAfter.QuantityMg != 200000-50200 {
		t.Fatalf("ожидался остаток HU %d мг, получено %d мг (err=%v)", 200000-50200, huAfter.QuantityMg, err)
	}
	if len(f.sim.PrintedJobs()) != 1 {
		t.Fatalf("ожидалось 1 задание печати ZPL, получено %d", len(f.sim.PrintedJobs()))
	}

	// 4. Просроченная поверка весов блокирует дозирование (Fail-Closed).
	expired := f.now.Add(-1 * time.Hour)
	if _, err := f.eq.ChangeStatus(ctx, f.metro, "SC-01", equipment.StatusChangeRequest{
		Status: equipment.StatusClean, CalibrationDueAt: &expired, Reason: "Имитация истечения поверки",
	}); err != nil {
		t.Fatalf("ChangeStatus expired cal: %v", err)
	}
	if _, err := f.svc.Dispense(ctx, f.op, DispenseRequest{
		BatchNumber: batch, RecipeID: f.recipeID, StepCode: "WD-EXC",
		HUID: f.huExc, ScaleID: "SC-01", ReAuthConfirmed: true,
	}); !errors.Is(err, equipment.ErrNotReadyForBatch) {
		t.Fatalf("ожидалась блокировка ErrNotReadyForBatch при просроченной поверке, получено: %v", err)
	}
}

// OQ-17: правило «четырёх глаз» при взвешивании АФС и расчёт целевой массы по Potency Compensation.
func TestOQ17_FourEyesAndPotencyCompensation(t *testing.T) {
	ctx := context.Background()
	batch := "BATCH-2026-OQ17"
	f := newWDFixture(t, batch)

	// Расчётная масса с учётом Assay=98.5% и Moisture=0.5% (ANHYDROUS): ~102033 мг (±1% => [101013..103053] мг).
	f.sim.SetReading("SC-01", ScaleReading{Stable: true, NetMg: 102033, TareMg: 1000, Unit: "g"})

	// 1. Без второго лица («четыре глаза») активный компонент блокируется.
	if _, err := f.svc.Dispense(ctx, f.op, DispenseRequest{
		BatchNumber: batch, RecipeID: f.recipeID, StepCode: "WD-API",
		HUID: f.huAPI, ScaleID: "SC-01", ReAuthConfirmed: true,
	}); !errors.Is(err, ErrFourEyesRequired) {
		t.Fatalf("ожидалась ошибка ErrFourEyesRequired, получено: %v", err)
	}

	// 2. Самоподписание (тот же оператор как Verifier) блокируется правилом «четырёх глаз».
	if _, err := f.svc.Dispense(ctx, f.op, DispenseRequest{
		BatchNumber: batch, RecipeID: f.recipeID, StepCode: "WD-API",
		HUID: f.huAPI, ScaleID: "SC-01", ReAuthConfirmed: true,
		Verifier: &f.op, VerifierReAuthConfirmed: true,
	}); !errors.Is(err, esign.ErrFourEyesViolation) {
		t.Fatalf("ожидалась ошибка esign.ErrFourEyesViolation, получено: %v", err)
	}

	// 3. Корректное подписание оператором + контролёром (supervisor) проходит успешно.
	rec, err := f.svc.Dispense(ctx, f.op, DispenseRequest{
		BatchNumber: batch, RecipeID: f.recipeID, StepCode: "WD-API",
		HUID: f.huAPI, ScaleID: "SC-01", ReAuthConfirmed: true,
		Verifier: &f.sup, VerifierReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatalf("ожидалось успешное дозирование АФС: %v", err)
	}
	if rec.CompensatedTargetMg != 102033 || rec.TargetActiveMg != 100000 {
		t.Fatalf("некорректная компенсация активности: target=%d, compensated=%d", rec.TargetActiveMg, rec.CompensatedTargetMg)
	}
	if rec.PerformerSignatureID == "" || rec.VerifierSignatureID == "" || rec.VerifierID != f.sup.ID {
		t.Fatalf("отсутствует двойная электронная подпись: %+v", rec)
	}
}

// Интеграционный тест связки: TCP-эмулятор весов/принтера <-> HTTP-шлюз device-gateway <-> HTTPGatewayClient <-> weighdispense.Service.
func TestGatewaySimulatorToWeighDispenseIntegration(t *testing.T) {
	ctx := context.Background()
	batch := "BATCH-2026-GW-INT"
	f := newWDFixture(t, batch)

	// 1. Локальный TCP-эмулятор весов MT-SICS (отдаёт 50.15 g == 50150 mg).
	scaleLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen scale: %v", err)
	}
	defer func() { _ = scaleLn.Close() }()
	go func() {
		for {
			conn, err := scaleLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					_, _ = c.Write([]byte("SI S      50.15 g   \r\n"))
				}
			}(conn)
		}
	}()

	// 2. Локальный TCP-эмулятор принтера ZPL.
	printerLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen printer: %v", err)
	}
	defer func() { _ = printerLn.Close() }()
	printedCh := make(chan string, 2)
	go func() {
		for {
			conn, err := printerLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				b, _ := io.ReadAll(io.LimitReader(c, 1<<20))
				printedCh <- string(b)
			}(conn)
		}
	}()

	// 3. HTTP-шлюз device-gateway (контракт /api/v1/scales/read и /api/v1/printers/print).
	gwMux := http.NewServeMux()
	gwMux.HandleFunc("POST /api/v1/scales/read", func(w http.ResponseWriter, r *http.Request) {
		conn, err := net.DialTimeout("tcp", scaleLn.Addr().String(), 2*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = conn.Write([]byte("SI\r\n"))
		line, _ := bufio.NewReader(conn).ReadString('\n')
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ScaleReading{
			ScaleID:   "SC-01",
			Stable:    strings.Contains(line, "SI S"),
			NetMg:     50150,
			TareMg:    0,
			GrossMg:   50150,
			Unit:      "g",
			RawFrame:  line,
			Timestamp: f.now,
		})
	})
	gwMux.HandleFunc("POST /api/v1/printers/print", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			PrinterID string `json:"printer_id"`
			JobID     string `json:"job_id"`
			Payload   string `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		conn, err := net.DialTimeout("tcp", printerLn.Addr().String(), 2*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		_, _ = conn.Write([]byte(body.Payload))
		_ = conn.Close()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(PrintReceipt{
			JobID:     body.JobID,
			PrinterID: body.PrinterID,
			Language:  "ZPL",
			Bytes:     len(body.Payload),
			PrintedAt: f.now,
		})
	})
	gwSrv := httptest.NewServer(gwMux)
	defer gwSrv.Close()

	// 4. Подключаем HTTPGatewayClient к weighdispense.Service и выполняем навеску.
	gwClient, err := NewHTTPGatewayClient(gwSrv.URL, 3*time.Second)
	if err != nil {
		t.Fatalf("NewHTTPGatewayClient: %v", err)
	}
	wdSvc, err := NewService(f.audit, f.esign, f.eq, f.rec, f.inv, gwClient, gwClient)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	wdSvc.SetClock(func() time.Time { return f.now })

	rec, err := wdSvc.Dispense(ctx, f.op, DispenseRequest{
		BatchNumber: batch, RecipeID: f.recipeID, StepCode: "WD-EXC",
		HUID: f.huExc, ScaleID: "SC-01", PrinterID: "PR-01", ReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatalf("Dispense через HTTPGatewayClient завершился с ошибкой: %v", err)
	}
	if rec.NetMg != 50150 || !strings.Contains(rec.RawFrame, "SI S") {
		t.Fatalf("некорректная телеграмма от шлюза: %+v", rec)
	}
	zplReceived := <-printedCh
	if !strings.Contains(zplReceived, batch) || !strings.Contains(zplReceived, "50150 mg") {
		t.Fatalf("принтер не получил ожидаемую этикетку ZPL: %q", zplReceived)
	}
}
