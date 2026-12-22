package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/ebr"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/weighdispense"
)

func registerStage3Routes(mux *http.ServeMux, withPerm permWrapper, deps Dependencies) {
	if deps.WeighDispense != nil {
		registerWeighDispenseRoutes(mux, withPerm, deps)
	}
	if deps.EBR != nil {
		registerEBRRoutes(mux, withPerm, deps)
	}
}

type httpDispenseRequest struct {
	BatchID                 string `json:"batch_id,omitempty"`
	BatchNumber             string `json:"batch_number"`
	RecipeID                string `json:"recipe_id"`
	StepCode                string `json:"step_code"`
	HUID                    string `json:"hu_id"`
	ScaleID                 string `json:"scale_id"`
	PrinterID               string `json:"printer_id,omitempty"`
	Reason                  string `json:"reason"`
	ReAuthConfirmed         bool   `json:"reauth_confirmed"`
	ReAuthProof             string `json:"reauth_proof,omitempty"`
	VerifierJWT             string `json:"verifier_jwt,omitempty"`
	VerifierReAuthConfirmed bool   `json:"verifier_reauth_confirmed,omitempty"`
	VerifierReAuthProof     string `json:"verifier_reauth_proof,omitempty"`
}

type httpExecuteStepRequest struct {
	StepCode                string         `json:"step_code"`
	EquipmentID             string         `json:"equipment_id,omitempty"`
	IPCInputs               []ebr.IPCInput `json:"ipc_inputs,omitempty"`
	Notes                   string         `json:"notes,omitempty"`
	Reason                  string         `json:"reason"`
	ReAuthConfirmed         bool           `json:"reauth_confirmed"`
	ReAuthProof             string         `json:"reauth_proof,omitempty"`
	VerifierJWT             string         `json:"verifier_jwt,omitempty"`
	VerifierReAuthConfirmed bool           `json:"verifier_reauth_confirmed,omitempty"`
	VerifierReAuthProof     string         `json:"verifier_reauth_proof,omitempty"`
}

func registerWeighDispenseRoutes(mux *http.ServeMux, withPerm permWrapper, deps Dependencies) {
	mux.Handle("GET /api/v1/weigh-dispense/records", withPerm(auth.PermBatchRead, func(w http.ResponseWriter, r *http.Request) {
		batchNumber := strings.TrimSpace(r.URL.Query().Get("batch_number"))
		items := deps.WeighDispense.ListRecords(r.Context(), batchNumber)
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("POST /api/v1/weigh-dispense/dispense", withPerm(auth.PermWeighDispense, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req httpDispenseRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		var verifier *auth.Principal
		if tok := strings.TrimSpace(req.VerifierJWT); tok != "" {
			vp, err := deps.Verifier.VerifyJWT(r.Context(), tok)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "INVALID_VERIFIER_TOKEN", "недействительный токен второго подписанта («четыре глаза»)")
				return
			}
			vp.TerminalID = p.TerminalID
			vp.ClientIP = p.ClientIP
			verifier = &vp
		}
		rec, err := deps.WeighDispense.Dispense(r.Context(), p, weighdispense.DispenseRequest{
			BatchID:                 req.BatchID,
			BatchNumber:             req.BatchNumber,
			RecipeID:                req.RecipeID,
			StepCode:                req.StepCode,
			HUID:                    req.HUID,
			ScaleID:                 req.ScaleID,
			PrinterID:               req.PrinterID,
			Reason:                  req.Reason,
			ReAuthConfirmed:         req.ReAuthConfirmed,
			ReAuthProof:             req.ReAuthProof,
			Verifier:                verifier,
			VerifierReAuthConfirmed: req.VerifierReAuthConfirmed,
			VerifierReAuthProof:     req.VerifierReAuthProof,
		})
		if err != nil {
			handleStage3Error(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, rec)
	}))
}

func registerEBRRoutes(mux *http.ServeMux, withPerm permWrapper, deps Dependencies) {
	mux.Handle("GET /api/v1/ebr/batches", withPerm(auth.PermBatchRead, func(w http.ResponseWriter, r *http.Request) {
		items := deps.EBR.ListBatches(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("POST /api/v1/ebr/batches", withPerm(auth.PermBatchExecute, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req ebr.CreateBatchRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		batch, err := deps.EBR.CreateBatchOrder(r.Context(), p, req)
		if err != nil {
			handleStage3Error(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, batch)
	}))

	mux.Handle("POST /api/v1/ebr/batches/{id}/start", withPerm(auth.PermBatchExecute, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		batchID := strings.TrimSpace(r.PathValue("id"))
		var req ebr.StartBatchRequest
		if r.ContentLength != 0 {
			if err := decodeJSONBody(w, r, &req); err != nil {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
				return
			}
		}
		batch, err := deps.EBR.StartBatch(r.Context(), p, batchID, req)
		if err != nil {
			handleStage3Error(w, err)
			return
		}
		writeJSON(w, http.StatusOK, batch)
	}))

	mux.Handle("POST /api/v1/ebr/batches/{id}/steps", withPerm(auth.PermBatchExecute, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		batchID := strings.TrimSpace(r.PathValue("id"))
		var req httpExecuteStepRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		var verifier *auth.Principal
		if tok := strings.TrimSpace(req.VerifierJWT); tok != "" {
			vp, err := deps.Verifier.VerifyJWT(r.Context(), tok)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "INVALID_VERIFIER_TOKEN", "недействительный токен второго подписанта («четыре глаза»)")
				return
			}
			vp.TerminalID = p.TerminalID
			vp.ClientIP = p.ClientIP
			verifier = &vp
		}
		stepRec, devs, err := deps.EBR.ExecuteStep(r.Context(), p, batchID, ebr.ExecuteStepRequest{
			StepCode:                req.StepCode,
			EquipmentID:             req.EquipmentID,
			IPCInputs:               req.IPCInputs,
			Notes:                   req.Notes,
			Reason:                  req.Reason,
			ReAuthConfirmed:         req.ReAuthConfirmed,
			ReAuthProof:             req.ReAuthProof,
			Verifier:                verifier,
			VerifierReAuthConfirmed: req.VerifierReAuthConfirmed,
			VerifierReAuthProof:     req.VerifierReAuthProof,
		})
		if err != nil {
			handleStage3Error(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"step":       stepRec,
			"deviations": devs,
		})
	}))

	mux.Handle("GET /api/v1/ebr/batches/{id}/rbe", withPerm(auth.PermBatchRead, func(w http.ResponseWriter, r *http.Request) {
		batchID := strings.TrimSpace(r.PathValue("id"))
		report, err := deps.EBR.GetRBEReport(r.Context(), batchID)
		if err != nil {
			handleStage3Error(w, err)
			return
		}
		writeJSON(w, http.StatusOK, report)
	}))

	mux.Handle("POST /api/v1/ebr/batches/{id}/release", withPerm(auth.PermBatchRelease, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		batchID := strings.TrimSpace(r.PathValue("id"))
		var req ebr.ReleaseBatchRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		rel, err := deps.EBR.ReleaseBatch(r.Context(), p, batchID, req)
		if err != nil {
			handleStage3Error(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rel)
	}))

	mux.Handle("GET /api/v1/deviations", withPerm(auth.PermDeviationRead, func(w http.ResponseWriter, r *http.Request) {
		batchID := strings.TrimSpace(r.URL.Query().Get("batch_id"))
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		items := deps.EBR.ListDeviations(r.Context(), batchID, status)
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("POST /api/v1/deviations/{id}/resolve", withPerm(auth.PermDeviationResolve, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		devID := strings.TrimSpace(r.PathValue("id"))
		var req ebr.ResolveDeviationRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		dev, err := deps.EBR.ResolveDeviation(r.Context(), p, devID, req)
		if err != nil {
			handleStage3Error(w, err)
			return
		}
		writeJSON(w, http.StatusOK, dev)
	}))
}

func handleStage3Error(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrForbidden), errors.Is(err, ebr.ErrQARoleRequired):
		writeError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
	case errors.Is(err, ebr.ErrBatchNotFound),
		errors.Is(err, ebr.ErrDeviationNotFound),
		errors.Is(err, ebr.ErrStepNotFound),
		errors.Is(err, weighdispense.ErrStepNotFound),
		errors.Is(err, equipment.ErrEquipmentNotFound),
		errors.Is(err, recipes.ErrRecipeNotFound),
		errors.Is(err, inventory.ErrHUNotFound),
		errors.Is(err, inventory.ErrLotNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, esign.ErrReAuthRequired):
		writeError(w, http.StatusUnauthorized, "REAUTH_REQUIRED", err.Error())
	case errors.Is(err, weighdispense.ErrInvalidInput),
		errors.Is(err, ebr.ErrInvalidInput),
		errors.Is(err, esign.ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	case errors.Is(err, weighdispense.ErrDeviceUnavailable):
		writeError(w, http.StatusBadGateway, "DEVICE_UNAVAILABLE", err.Error())
	case errors.Is(err, weighdispense.ErrOutOfTolerance),
		errors.Is(err, weighdispense.ErrUnstableReading),
		errors.Is(err, weighdispense.ErrRecipeNotApproved),
		errors.Is(err, weighdispense.ErrMaterialMismatch),
		errors.Is(err, weighdispense.ErrLotNotApproved),
		errors.Is(err, weighdispense.ErrFEFOViolation),
		errors.Is(err, weighdispense.ErrFourEyesRequired),
		errors.Is(err, equipment.ErrNotReadyForBatch),
		errors.Is(err, ebr.ErrDuplicateBatchNumber),
		errors.Is(err, ebr.ErrRecipeNotApproved),
		errors.Is(err, ebr.ErrInvalidBatchState),
		errors.Is(err, ebr.ErrStepOutOfOrder),
		errors.Is(err, ebr.ErrStepAlreadyExecuted),
		errors.Is(err, ebr.ErrDispenseRequired),
		errors.Is(err, ebr.ErrFourEyesRequired),
		errors.Is(err, ebr.ErrDeviationAlreadyClosed),
		errors.Is(err, ebr.ErrReleaseBlocked),
		errors.Is(err, esign.ErrFourEyesViolation),
		errors.Is(err, esign.ErrInsufficientCosignRole):
		writeError(w, http.StatusConflict, "CONFLICT", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
	}
}
