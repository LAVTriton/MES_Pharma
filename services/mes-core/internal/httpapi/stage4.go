package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/integrations"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/reports"
)

func registerStage4Routes(
	mux *http.ServeMux,
	withPerm func(auth.Permission, http.HandlerFunc) http.Handler,
	deps Dependencies,
) {
	// Интеграционный контур (ERP / SAP EWM, LIMS, сериализация «Честный ЗНАК» / МДЛП).
	mux.Handle("GET /api/v1/integrations/status", withPerm(auth.PermIntegrationsRead, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, deps.Integrations.Status())
	}))

	mux.Handle("GET /api/v1/integrations/events", withPerm(auth.PermIntegrationsRead, func(w http.ResponseWriter, r *http.Request) {
		items := deps.Integrations.ListEvents(r.URL.Query().Get("system"))
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("GET /api/v1/integrations/erp/orders", withPerm(auth.PermIntegrationsRead, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		orders, err := deps.Integrations.FetchERPOrders(r.Context(), p)
		if err != nil {
			handleIntegrationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": orders, "total": len(orders)})
	}))

	mux.Handle("POST /api/v1/integrations/erp/confirm-batch", withPerm(auth.PermIntegrationsSync, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req integrations.BatchConfirmationRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		ack, err := deps.Integrations.ConfirmBatchToERP(r.Context(), p, req)
		if err != nil {
			handleIntegrationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ack)
	}))

	mux.Handle("GET /api/v1/integrations/lims/coa", withPerm(auth.PermIntegrationsRead, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		coa, err := deps.Integrations.FetchLIMSCoA(r.Context(), p, r.URL.Query().Get("lot_number"))
		if err != nil {
			handleIntegrationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, coa)
	}))

	mux.Handle("POST /api/v1/integrations/lims/coa", withPerm(auth.PermIntegrationsSync, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req integrations.SampleAnalysisRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		ticket, err := deps.Integrations.RequestLIMSSample(r.Context(), p, req)
		if err != nil {
			handleIntegrationError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, ticket)
	}))

	mux.Handle("POST /api/v1/integrations/serialization/order", withPerm(auth.PermIntegrationsSync, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req integrations.OrderCodesRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		res, err := deps.Integrations.OrderSerializationCodes(r.Context(), p, req)
		if err != nil {
			handleIntegrationError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, res)
	}))

	mux.Handle("POST /api/v1/integrations/serialization/aggregate", withPerm(auth.PermIntegrationsSync, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req integrations.AggregationReportRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		res, err := deps.Integrations.AggregateSerializationCodes(r.Context(), p, req)
		if err != nil {
			handleIntegrationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}))

	// Модуль регламентной отчётности GMP.
	mux.Handle("POST /api/v1/reports/batch-dossier", withPerm(auth.PermReportsExport, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req struct {
			BatchID string `json:"batch_id"`
		}
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		dossier, err := deps.Reports.GenerateBatchDossier(r.Context(), p, req.BatchID)
		if err != nil {
			handleReportsError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, dossier)
	}))

	mux.Handle("GET /api/v1/reports/batch-dossier", withPerm(auth.PermReportsRead, func(w http.ResponseWriter, r *http.Request) {
		items := deps.Reports.ListBatchDossiers(r.Context(), r.URL.Query().Get("batch_id"))
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}))

	mux.Handle("GET /api/v1/reports/batch-dossier/{id}/html", withPerm(auth.PermReportsRead, func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		dossier, err := deps.Reports.GetBatchDossier(r.Context(), id)
		if err != nil {
			handleReportsError(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = reports.WriteDossierHTML(w, dossier)
	}))

	mux.Handle("GET /api/v1/reports/genealogy", withPerm(auth.PermReportsRead, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		q := r.URL.Query()
		rep, err := deps.Reports.GenerateGenealogyReport(
			r.Context(),
			p,
			strings.TrimSpace(q.Get("batch_number")),
			strings.TrimSpace(q.Get("lot_id")),
			strings.TrimSpace(q.Get("hu_id")),
		)
		if err != nil {
			handleReportsError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rep)
	}))

	mux.Handle("GET /api/v1/reports/deviations", withPerm(auth.PermReportsRead, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		rep, err := deps.Reports.GenerateDeviationReport(r.Context(), p, strings.TrimSpace(r.URL.Query().Get("batch_id")))
		if err != nil {
			handleReportsError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rep)
	}))

	mux.Handle("GET /api/v1/reports/audit-export", withPerm(auth.PermReportsExport, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		q := r.URL.Query()
		rep, err := deps.Reports.ExportAuditReport(r.Context(), p, audit.Filter{
			EntityType: strings.TrimSpace(q.Get("entity_type")),
			ActorID:    strings.TrimSpace(q.Get("actor_id")),
			Action:     strings.TrimSpace(q.Get("action")),
			Limit:      parseIntQuery(q.Get("limit"), 500),
			Offset:     parseIntQuery(q.Get("offset"), 0),
		})
		if err != nil {
			handleReportsError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rep)
	}))
}

func handleIntegrationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, integrations.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_INTEGRATION_REQUEST", err.Error())
	case errors.Is(err, integrations.ErrNotFound):
		writeError(w, http.StatusNotFound, "INTEGRATION_NOT_FOUND", err.Error())
	case errors.Is(err, integrations.ErrConflict):
		writeError(w, http.StatusConflict, "INTEGRATION_CONFLICT", err.Error())
	case errors.Is(err, integrations.ErrFailClosedNotConfigured):
		writeError(w, http.StatusServiceUnavailable, "FAIL_CLOSED_NOT_CONFIGURED", err.Error())
	default:
		writeError(w, http.StatusServiceUnavailable, "INTEGRATION_UNAVAILABLE", err.Error())
	}
}

func handleReportsError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, reports.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_REPORT_REQUEST", err.Error())
	case errors.Is(err, reports.ErrNotFound):
		writeError(w, http.StatusNotFound, "REPORT_NOT_FOUND", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "REPORT_ERROR", err.Error())
	}
}
