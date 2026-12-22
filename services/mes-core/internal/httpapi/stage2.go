package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
)

type permWrapper func(perm auth.Permission, h http.HandlerFunc) http.Handler

func registerStage2Routes(mux *http.ServeMux, withPerm permWrapper, deps Dependencies) {
	if deps.Equipment != nil {
		registerEquipmentRoutes(mux, withPerm, deps.Equipment)
	}
	if deps.Recipes != nil {
		registerRecipeRoutes(mux, withPerm, deps.Recipes)
	}
	if deps.Inventory != nil {
		registerInventoryRoutes(mux, withPerm, deps.Inventory)
	}
}

func registerEquipmentRoutes(mux *http.ServeMux, withPerm permWrapper, svc *equipment.Service) {
	mux.Handle("GET /api/v1/equipment/rooms", withPerm(auth.PermEquipmentRead, func(w http.ResponseWriter, r *http.Request) {
		items := svc.ListRooms(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("POST /api/v1/equipment/rooms", withPerm(auth.PermEquipmentManage, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req equipment.CreateRoomRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		room, err := svc.CreateRoom(r.Context(), p, req)
		if err != nil {
			handleEquipmentError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, room)
	}))

	mux.Handle("GET /api/v1/equipment", withPerm(auth.PermEquipmentRead, func(w http.ResponseWriter, r *http.Request) {
		items := svc.ListEquipment(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("POST /api/v1/equipment", withPerm(auth.PermEquipmentManage, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req equipment.CreateEquipmentRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		eq, err := svc.CreateEquipment(r.Context(), p, req)
		if err != nil {
			handleEquipmentError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, eq)
	}))

	mux.Handle("POST /api/v1/equipment/{id}/status", withPerm(auth.PermEquipmentManage, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req equipment.StatusChangeRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		eq, err := svc.ChangeStatus(r.Context(), p, r.PathValue("id"), req)
		if err != nil {
			handleEquipmentError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, eq)
	}))

	mux.Handle("POST /api/v1/equipment/{id}/line-clearance", withPerm(auth.PermEquipmentClearance, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req equipment.LineClearanceRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		lc, err := svc.RecordLineClearance(r.Context(), p, r.PathValue("id"), req)
		if err != nil {
			handleEquipmentError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, lc)
	}))

	mux.Handle("POST /api/v1/equipment/{id}/calibration-oot", withPerm(auth.PermEquipmentCalibrate, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req equipment.CalibrationOOTRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		var detectedAt, lastCal time.Time
		if req.DetectedAt != nil {
			detectedAt = *req.DetectedAt
		}
		if req.LastValidCalibrationAt != nil {
			lastCal = *req.LastValidCalibrationAt
		}
		report, err := svc.ReportCalibrationOOT(r.Context(), p, r.PathValue("id"), detectedAt, lastCal, req.Reason)
		if err != nil {
			handleEquipmentError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, report)
	}))

	mux.Handle("GET /api/v1/equipment/{id}/readiness", withPerm(auth.PermEquipmentRead, func(w http.ResponseWriter, r *http.Request) {
		batch := strings.TrimSpace(r.URL.Query().Get("batch_number"))
		res, err := svc.ValidateReadyForBatch(r.Context(), r.PathValue("id"), batch, time.Now().UTC())
		if err != nil {
			if errors.Is(err, equipment.ErrNotReadyForBatch) {
				writeJSON(w, http.StatusConflict, res)
				return
			}
			handleEquipmentError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}))

	mux.Handle("GET /api/v1/equipment/{id}/elogbook", withPerm(auth.PermEquipmentRead, func(w http.ResponseWriter, r *http.Request) {
		items := svc.ListLogbook(r.Context(), r.PathValue("id"))
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))
}

func registerRecipeRoutes(mux *http.ServeMux, withPerm permWrapper, svc *recipes.Service) {
	mux.Handle("GET /api/v1/recipes", withPerm(auth.PermRecipeRead, func(w http.ResponseWriter, r *http.Request) {
		items := svc.List(r.Context(), r.URL.Query().Get("code"))
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("POST /api/v1/recipes", withPerm(auth.PermRecipeManage, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req recipes.CreateRecipeRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		rec, err := svc.Create(r.Context(), p, req)
		if err != nil {
			handleRecipeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, rec)
	}))

	mux.Handle("POST /api/v1/recipes/{id}/submit", withPerm(auth.PermRecipeManage, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req struct {
			Reason string `json:"reason"`
		}
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		rec, err := svc.SubmitForReview(r.Context(), p, r.PathValue("id"), req.Reason)
		if err != nil {
			handleRecipeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rec)
	}))

	mux.Handle("POST /api/v1/recipes/{id}/approve", withPerm(auth.PermRecipeApprove, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req recipes.ApproveRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		rec, err := svc.Approve(r.Context(), p, r.PathValue("id"), req)
		if err != nil {
			handleRecipeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rec)
	}))

	mux.Handle("POST /api/v1/recipes/{id}/potency-calc", withPerm(auth.PermRecipeRead, func(w http.ResponseWriter, r *http.Request) {
		if _, err := svc.Get(r.Context(), r.PathValue("id")); err != nil {
			handleRecipeError(w, err)
			return
		}
		var req recipes.PotencyInput
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		res, err := recipes.CalculatePotencyCompensatedMass(req)
		if err != nil {
			handleRecipeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}))
}

func registerInventoryRoutes(mux *http.ServeMux, withPerm permWrapper, svc *inventory.Service) {
	mux.Handle("GET /api/v1/inventory/lots", withPerm(auth.PermInventoryRead, func(w http.ResponseWriter, r *http.Request) {
		items := svc.ListLots(r.Context(), r.URL.Query().Get("material_code"))
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("POST /api/v1/inventory/lots", withPerm(auth.PermInventoryOperate, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req inventory.CreateLotRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		lot, err := svc.CreateLot(r.Context(), p, req)
		if err != nil {
			handleInventoryError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, lot)
	}))

	mux.Handle("POST /api/v1/inventory/lots/{id}/quality-status", withPerm(auth.PermInventoryQuality, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req inventory.ChangeQualityStatusRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		lot, err := svc.ChangeQualityStatus(r.Context(), p, r.PathValue("id"), req)
		if err != nil {
			handleInventoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, lot)
	}))

	mux.Handle("GET /api/v1/inventory/hus", withPerm(auth.PermInventoryRead, func(w http.ResponseWriter, r *http.Request) {
		items := svc.ListHUs(r.Context(), r.URL.Query().Get("material_code"))
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("POST /api/v1/inventory/hus", withPerm(auth.PermInventoryOperate, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req inventory.CreateHURequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		hu, err := svc.CreateHU(r.Context(), p, req)
		if err != nil {
			handleInventoryError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, hu)
	}))

	mux.Handle("POST /api/v1/inventory/fefo-allocate", withPerm(auth.PermInventoryOperate, func(w http.ResponseWriter, r *http.Request) {
		var req inventory.FEFORequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		asOf := time.Now().UTC()
		if req.AsOf != nil {
			asOf = *req.AsOf
		}
		res, err := svc.AllocateFEFO(r.Context(), req.MaterialCode, req.RequiredMg, asOf)
		if err != nil {
			handleInventoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}))

	mux.Handle("GET /api/v1/inventory/movements", withPerm(auth.PermInventoryRead, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		items := svc.ListMovements(r.Context(), q.Get("batch_number"), q.Get("lot_id"), q.Get("hu_id"))
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("POST /api/v1/inventory/movements", withPerm(auth.PermInventoryOperate, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req inventory.MovementRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		mv, err := svc.RecordMovement(r.Context(), p, req)
		if err != nil {
			handleInventoryError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, mv)
	}))

	mux.Handle("GET /api/v1/inventory/genealogy", withPerm(auth.PermInventoryRead, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		rep, err := svc.GetGenealogy(r.Context(), q.Get("batch_number"), q.Get("lot_id"), q.Get("hu_id"))
		if err != nil {
			handleInventoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rep)
	}))
}

func handleEquipmentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, equipment.ErrRoomNotFound), errors.Is(err, equipment.ErrEquipmentNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, equipment.ErrDuplicateCode):
		writeError(w, http.StatusConflict, "DUPLICATE_CODE", err.Error())
	case errors.Is(err, equipment.ErrLineClearanceFourEyes):
		writeError(w, http.StatusForbidden, "FOUR_EYES_VIOLATION", err.Error())
	case errors.Is(err, equipment.ErrLineClearanceIncomplete), errors.Is(err, equipment.ErrInvalidInput), errors.Is(err, equipment.ErrCalibrationOOTRange):
		writeError(w, http.StatusBadRequest, "INVALID_EQUIPMENT_REQUEST", err.Error())
	case errors.Is(err, equipment.ErrNotReadyForBatch):
		writeError(w, http.StatusConflict, "EQUIPMENT_NOT_READY", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "EQUIPMENT_ERROR", "внутренняя ошибка модуля оборудования")
	}
}

func handleRecipeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, recipes.ErrRecipeNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, recipes.ErrDuplicateVersion), errors.Is(err, recipes.ErrRecipeImmutable), errors.Is(err, recipes.ErrInvalidTransition):
		writeError(w, http.StatusConflict, "RECIPE_CONFLICT", err.Error())
	case errors.Is(err, recipes.ErrQARoleRequired):
		writeError(w, http.StatusForbidden, "QA_ROLE_REQUIRED", err.Error())
	case errors.Is(err, esign.ErrReAuthRequired):
		writeError(w, http.StatusUnauthorized, "REAUTH_REQUIRED", err.Error())
	case errors.Is(err, recipes.ErrInvalidInput), errors.Is(err, recipes.ErrInvalidPotencyParams):
		writeError(w, http.StatusBadRequest, "INVALID_RECIPE_REQUEST", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "RECIPE_ERROR", "внутренняя ошибка модуля рецептур")
	}
}

func handleInventoryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, inventory.ErrLotNotFound), errors.Is(err, inventory.ErrHUNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, inventory.ErrDuplicateCode), errors.Is(err, inventory.ErrRejectedLotImmutable),
		errors.Is(err, inventory.ErrLotNotApproved), errors.Is(err, inventory.ErrInsufficientStock):
		writeError(w, http.StatusConflict, "INVENTORY_CONFLICT", err.Error())
	case errors.Is(err, inventory.ErrQARoleRequired):
		writeError(w, http.StatusForbidden, "QA_ROLE_REQUIRED", err.Error())
	case errors.Is(err, esign.ErrReAuthRequired):
		writeError(w, http.StatusUnauthorized, "REAUTH_REQUIRED", err.Error())
	case errors.Is(err, inventory.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_INVENTORY_REQUEST", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "INVENTORY_ERROR", "внутренняя ошибка модуля движения сырья")
	}
}
