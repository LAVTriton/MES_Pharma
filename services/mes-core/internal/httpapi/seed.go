package httpapi

import (
	"context"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/ebr"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/weighdispense"
)

// seedDevData заполняет демонстрационные данные Этапа 2 исключительно для локальной среды DEV.
// Вызов этой функции в среде PROD программно исключён в BuildDependencies.
func seedDevData(deps Dependencies) error {
	ctx := context.Background()
	if len(deps.Equipment.ListRooms(ctx)) > 0 {
		return nil
	}
	now := time.Now().UTC()

	metro := auth.Principal{
		ID: "10000000-0000-4000-8000-000000000004", Login: "volkov.met", FullName: "Волков Игорь Николаевич",
		Roles: []auth.Role{auth.RoleMetrologist}, AuthTime: now, TerminalID: "DEV-SEED", ClientIP: "127.0.0.1",
	}
	sup := auth.Principal{
		ID: "10000000-0000-4000-8000-000000000002", Login: "smirnova.sup", FullName: "Смирнова Е.В.",
		Roles: []auth.Role{auth.RoleSupervisor}, AuthTime: now, TerminalID: "DEV-SEED", ClientIP: "127.0.0.1",
	}
	qa := auth.Principal{
		ID: "10000000-0000-4000-8000-000000000003", Login: "kuznetsov.qa", FullName: "Кузнецов Дмитрий Сергеевич",
		Roles: []auth.Role{auth.RoleQA}, AuthTime: now, TerminalID: "DEV-SEED", ClientIP: "127.0.0.1",
	}
	op := auth.Principal{
		ID: "10000000-0000-4000-8000-000000000001", Login: "ivanov.op", FullName: "Иванов И.И.",
		Roles: []auth.Role{auth.RoleOperator}, AuthTime: now, TerminalID: "DEV-SEED", ClientIP: "127.0.0.1",
	}

	cht := now.Add(24 * time.Hour)
	lastCal := now.Add(-30 * 24 * time.Hour)
	calDue := now.Add(180 * 24 * time.Hour)

	if _, err := deps.Equipment.CreateRoom(ctx, metro, equipment.CreateRoomRequest{
		ID: "WC-01", SiteCode: "SITE-MSK", AreaCode: "DISP-01", Code: "WC-01",
		Name: "Весовая кабина №1 (ламинарный поток)", CleanClass: "D", Status: equipment.StatusClean, CleanHoldUntil: &cht,
	}); err != nil {
		return err
	}
	if _, err := deps.Equipment.CreateEquipment(ctx, metro, equipment.CreateEquipmentRequest{
		ID: "SC-01", RoomID: "WC-01", Code: "SC-01", Name: "Весы аналитические Sartorius Cubis II",
		Kind: "SCALE", Manufacturer: "Sartorius", SerialNumber: "SRT-2026-0041",
		Status: equipment.StatusClean, CleanHoldUntil: &cht, LastCalibrationAt: &lastCal, CalibrationDueAt: &calDue,
	}); err != nil {
		return err
	}
	if _, err := deps.Equipment.CreateEquipment(ctx, metro, equipment.CreateEquipmentRequest{
		ID: "PR-01", RoomID: "WC-01", Code: "PR-01", Name: "Принтер этикеток Zebra ZT411 (TLS)",
		Kind: "LABEL_PRINTER", Manufacturer: "Zebra", SerialNumber: "ZBR-2026-0118",
		Status: equipment.StatusClean, CleanHoldUntil: &cht,
	}); err != nil {
		return err
	}

	blocks := []recipes.BuildingBlock{
		{Sequence: 1, Code: "LC-01", Type: recipes.BlockLineClearance, Title: "Очистка весовой кабины WC-01 и весов SC-01"},
		{
			Sequence: 2, Code: "WD-API-01", Type: recipes.BlockWeighAndDispense, Title: "Отвешивание АФС Парацетамол (с компенсацией активности)",
			MaterialCode: "API-PAR-01", PotencyAdjusted: true, PotencyBasis: "ANHYDROUS",
			Tolerance: recipes.ToleranceSpec{NominalMg: 10_000_000, TolerancePct: 0.5, DisplayUnit: "kg", RequireFourEyes: true},
		},
		{Sequence: 3, Code: "LBL-01", Type: recipes.BlockLabelPrinting, Title: "Печать этикетки отвешенного тарного места (GS1 DataMatrix)"},
	}
	r1, err := deps.Recipes.Create(ctx, sup, recipes.CreateRecipeRequest{
		Code: "MBR-PAR-500", ProductCode: "PROD-PAR-500", ProductName: "Парацетамол таблетки 500 мг",
		DosageForm: "SOLID", VersionMajor: 1, VersionMinor: 0, Blocks: blocks,
	})
	if err != nil {
		return err
	}
	if _, err := deps.Recipes.SubmitForReview(ctx, sup, r1.ID, "Первичное утверждение мастер-рецептуры DEV"); err != nil {
		return err
	}
	if _, err := deps.Recipes.Approve(ctx, qa, r1.ID, recipes.ApproveRequest{
		Reason: "Утверждение демонстрационной мастер-рецептуры MBR-PAR-500 v1.0", ReAuthConfirmed: true,
	}); err != nil {
		return err
	}

	lot1, err := deps.Inventory.CreateLot(ctx, op, inventory.CreateLotRequest{
		MaterialCode: "API-PAR-01", MaterialName: "Парацетамол субстанция (АФС)", SupplierLot: "SUP-PAR-881", InternalLot: "LOT-API-2026-01",
		CoA:            inventory.CoA{Number: "COA-2026-001", AssayPercent: 98.5, MoisturePercent: 0.4, PotencyBasis: "ANHYDROUS"},
		ManufacturedAt: now.Add(-60 * 24 * time.Hour), ExpiryDate: now.Add(90 * 24 * time.Hour),
	})
	if err != nil {
		return err
	}
	if _, err := deps.Inventory.ChangeQualityStatus(ctx, qa, lot1.ID, inventory.ChangeQualityStatusRequest{
		Status: inventory.StatusApproved, Reason: "Партия одобрена по результатам входного контроля ОКК", ReAuthConfirmed: true,
	}); err != nil {
		return err
	}
	if _, err := deps.Inventory.CreateHU(ctx, op, inventory.CreateHURequest{
		HUCode: "HU-2026-0001", SSCC: "001460700000000001", GTIN: "04607000000017",
		LotID: lot1.ID, QuantityMg: 25_000_000, StorageZone: "WH-APPROVED-A1",
	}); err != nil {
		return err
	}

	lot2, err := deps.Inventory.CreateLot(ctx, op, inventory.CreateLotRequest{
		MaterialCode: "API-PAR-01", MaterialName: "Парацетамол субстанция (АФС)", SupplierLot: "SUP-PAR-905", InternalLot: "LOT-API-2026-02",
		CoA:            inventory.CoA{Number: "COA-2026-002", AssayPercent: 99.2, MoisturePercent: 0.2, PotencyBasis: "ANHYDROUS"},
		ManufacturedAt: now.Add(-20 * 24 * time.Hour), ExpiryDate: now.Add(180 * 24 * time.Hour),
	})
	if err != nil {
		return err
	}
	if _, err := deps.Inventory.ChangeQualityStatus(ctx, qa, lot2.ID, inventory.ChangeQualityStatusRequest{
		Status: inventory.StatusApproved, Reason: "Партия одобрена по результатам входного контроля ОКК", ReAuthConfirmed: true,
	}); err != nil {
		return err
	}
	if _, err := deps.Inventory.CreateHU(ctx, op, inventory.CreateHURequest{
		HUCode: "HU-2026-0002", SSCC: "001460700000000002", GTIN: "04607000000017",
		LotID: lot2.ID, QuantityMg: 50_000_000, StorageZone: "WH-APPROVED-A2",
	}); err != nil {
		return err
	}

	lot3, err := deps.Inventory.CreateLot(ctx, op, inventory.CreateLotRequest{
		MaterialCode: "API-PAR-01", MaterialName: "Парацетамол субстанция (АФС)", SupplierLot: "SUP-PAR-999", InternalLot: "LOT-API-2026-03",
		CoA:            inventory.CoA{Number: "COA-2026-003", AssayPercent: 99.0, MoisturePercent: 0.3, PotencyBasis: "ANHYDROUS"},
		ManufacturedAt: now.Add(-5 * 24 * time.Hour), ExpiryDate: now.Add(240 * 24 * time.Hour),
	})
	if err != nil {
		return err
	}
	if _, err := deps.Inventory.CreateHU(ctx, op, inventory.CreateHURequest{
		HUCode: "HU-2026-0003", SSCC: "001460700000000003", GTIN: "04607000000017",
		LotID: lot3.ID, QuantityMg: 30_000_000, StorageZone: "WH-QUARANTINE-Q1",
	}); err != nil {
		return err
	}

	// Демонстрационная серия eBR и преднастроенное показание весов SC-01 для DEV.
	if deps.SimDevices != nil {
		deps.SimDevices.SetReading("SC-01", weighdispense.ScaleReading{
			Stable: true, NetMg: 10_193_057, TareMg: 5000, Unit: "g",
		})
	}
	if deps.EBR != nil {
		if _, err := deps.EBR.CreateBatchOrder(ctx, op, ebr.CreateBatchRequest{
			BatchNumber:        "BATCH-2026-DEMO-01",
			RecipeID:           r1.ID,
			PrimaryEquipmentID: "SC-01",
			PlannedSizeMg:      10_000_000,
		}); err != nil {
			return err
		}
	}

	return nil
}
