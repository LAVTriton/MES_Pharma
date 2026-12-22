// Пакет hubapi реализует HTTP API изолированного шлюза корпоративных интеграций integration-hub.
package hubapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/integration-hub/internal/adapters"
	"github.com/LAVTriton/MES_Pharma/services/integration-hub/internal/simulators"
)

const maxHubBodyBytes = 1 << 20 // 1 MiB

// Config — конфигурация Integration Hub.
type Config struct {
	Env                  string
	Mode                 adapters.IntegrationMode
	ListenAddr           string
	ERPBaseURL           string
	ERPAuthValue         string
	LIMSBaseURL          string
	LIMSAuthValue        string
	SerializationBaseURL string
	SerializationAPIKey  string
	Timeout              time.Duration
}

// LoadConfigFromEnv загружает конфигурацию Integration Hub из переменных окружения.
func LoadConfigFromEnv() Config {
	env := getenv("MES_ENV", "dev")
	modeRaw := strings.ToUpper(strings.TrimSpace(os.Getenv("MES_INTEGRATION_MODE")))
	mode := adapters.ModeLive
	if modeRaw == string(adapters.ModeSimulator) {
		mode = adapters.ModeSimulator
	} else if modeRaw == "" && env != "prod" &&
		strings.TrimSpace(os.Getenv("MES_ERP_BASE_URL")) == "" &&
		strings.TrimSpace(os.Getenv("MES_LIMS_BASE_URL")) == "" &&
		strings.TrimSpace(os.Getenv("MES_SERIALIZATION_BASE_URL")) == "" {
		mode = adapters.ModeSimulator
	}

	return Config{
		Env:                  env,
		Mode:                 mode,
		ListenAddr:           getenv("HUB_LISTEN_ADDR", getenv("HUB_HEALTH_ADDR", "127.0.0.1:8092")),
		ERPBaseURL:           strings.TrimSpace(os.Getenv("MES_ERP_BASE_URL")),
		ERPAuthValue:         strings.TrimSpace(os.Getenv("MES_ERP_AUTH_HEADER_VALUE")),
		LIMSBaseURL:          strings.TrimSpace(os.Getenv("MES_LIMS_BASE_URL")),
		LIMSAuthValue:        strings.TrimSpace(os.Getenv("MES_LIMS_AUTH_HEADER_VALUE")),
		SerializationBaseURL: strings.TrimSpace(os.Getenv("MES_SERIALIZATION_BASE_URL")),
		SerializationAPIKey:  strings.TrimSpace(os.Getenv("MES_SERIALIZATION_API_KEY")),
		Timeout:              10 * time.Second,
	}
}

func getenv(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

// IntegrationEvent — неизменяемая запись журнала обменов с внешними системами.
type IntegrationEvent struct {
	ID             int64     `json:"id"`
	Direction      string    `json:"direction"`
	System         string    `json:"system"`
	Operation      string    `json:"operation"`
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	CorrelationID  string    `json:"correlation_id,omitempty"`
	Status         string    `json:"status"`
	Summary        string    `json:"summary"`
	ErrorMessage   string    `json:"error_message,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// SystemStatus описывает состояние отдельного коннектора внешней системы.
type SystemStatus struct {
	System     string `json:"system"`
	Mode       string `json:"mode"`
	Configured bool   `json:"configured"`
	State      string `json:"state"`
}

// Server инкапсулирует адаптеры, автономные симуляторы (вне PROD) и журнал событий.
type Server struct {
	cfg           Config
	erp           adapters.ERPClient
	lims          adapters.LIMSClient
	serialization adapters.SerializationClient
	simSuite      *simulators.Suite

	erpConfigured  bool
	limsConfigured bool
	serConfigured  bool

	mu     sync.RWMutex
	events []IntegrationEvent
}

// NewServer создаёт сервер Integration Hub с проверкой запрета симуляторов в PROD.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Env == "" {
		cfg.Env = "dev"
	}
	if cfg.Mode == "" {
		cfg.Mode = adapters.ModeLive
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}

	srv := &Server{cfg: cfg}

	if cfg.Mode == adapters.ModeSimulator {
		if err := simulators.ValidateSimulatorAllowed(cfg.Env); err != nil {
			return nil, err
		}
		suite, err := simulators.NewSuite(cfg.Env)
		if err != nil {
			return nil, err
		}
		srv.simSuite = suite
		srv.erp = suite.ERP
		srv.lims = suite.LIMS
		srv.serialization = suite.Serialization
		srv.erpConfigured = true
		srv.limsConfigured = true
		srv.serConfigured = true
		return srv, nil
	}

	// Режим LIVE: при отсутствии адреса внешней системы действует Fail-Closed.
	if cfg.ERPBaseURL != "" {
		c, err := adapters.NewHTTPErpAdapter(adapters.HTTPAdapterConfig{
			BaseURL:    cfg.ERPBaseURL,
			Timeout:    cfg.Timeout,
			AuthHeader: "Authorization",
			AuthValue:  cfg.ERPAuthValue,
		})
		if err != nil {
			return nil, err
		}
		srv.erp = c
		srv.erpConfigured = true
	} else {
		srv.erp = adapters.FailClosedERPClient{}
	}

	if cfg.LIMSBaseURL != "" {
		c, err := adapters.NewHTTPLimsAdapter(adapters.HTTPAdapterConfig{
			BaseURL:    cfg.LIMSBaseURL,
			Timeout:    cfg.Timeout,
			AuthHeader: "Authorization",
			AuthValue:  cfg.LIMSAuthValue,
		})
		if err != nil {
			return nil, err
		}
		srv.lims = c
		srv.limsConfigured = true
	} else {
		srv.lims = adapters.FailClosedLIMSClient{}
	}

	if cfg.SerializationBaseURL != "" {
		c, err := adapters.NewHTTPSerializationAdapter(adapters.HTTPAdapterConfig{
			BaseURL:      cfg.SerializationBaseURL,
			Timeout:      cfg.Timeout,
			APIKeyHeader: "X-API-Key",
			APIKeyValue:  cfg.SerializationAPIKey,
		})
		if err != nil {
			return nil, err
		}
		srv.serialization = c
		srv.serConfigured = true
	} else {
		srv.serialization = adapters.FailClosedSerializationClient{}
	}

	return srv, nil
}

func (s *Server) recordEvent(direction, system, op, idemKey, corrID, status, summary, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, IntegrationEvent{
		ID:             int64(len(s.events) + 1),
		Direction:      direction,
		System:         system,
		Operation:      op,
		IdempotencyKey: idemKey,
		CorrelationID:  corrID,
		Status:         status,
		Summary:        summary,
		ErrorMessage:   errMsg,
		CreatedAt:      time.Now().UTC(),
	})
}

func (s *Server) listEvents(system string) []IntegrationEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]IntegrationEvent, 0, len(s.events))
	filter := strings.ToUpper(strings.TrimSpace(system))
	for _, ev := range s.events {
		if filter != "" && ev.System != filter {
			continue
		}
		out = append(out, ev)
	}
	return out
}

func (s *Server) statusPayload() map[string]any {
	stateOf := func(configured bool) string {
		if configured {
			if s.cfg.Mode == adapters.ModeSimulator {
				return "SIMULATOR_READY"
			}
			return "LIVE_CONNECTED"
		}
		return "FAIL_CLOSED_UNCONFIGURED"
	}
	return map[string]any{
		"env":  s.cfg.Env,
		"mode": s.cfg.Mode,
		"systems": []SystemStatus{
			{System: "ERP", Mode: string(s.cfg.Mode), Configured: s.erpConfigured, State: stateOf(s.erpConfigured)},
			{System: "LIMS", Mode: string(s.cfg.Mode), Configured: s.limsConfigured, State: stateOf(s.limsConfigured)},
			{System: "SERIALIZATION", Mode: string(s.cfg.Mode), Configured: s.serConfigured, State: stateOf(s.serConfigured)},
		},
	}
}

// Handler возвращает HTTP-маршрутизатор Integration Hub.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "ready",
			"env":    s.cfg.Env,
			"mode":   s.cfg.Mode,
		})
	})
	mux.HandleFunc("GET /api/v1/integrations/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.statusPayload())
	})
	mux.HandleFunc("GET /api/v1/integrations/events", func(w http.ResponseWriter, r *http.Request) {
		items := s.listEvents(r.URL.Query().Get("system"))
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	})

	// ERP / SAP EWM
	mux.HandleFunc("GET /api/v1/integrations/erp/orders", func(w http.ResponseWriter, r *http.Request) {
		orders, err := s.erp.FetchProductionOrders(r.Context())
		if err != nil {
			s.recordEvent("INBOUND", "ERP", "fetch_orders", "", "", "FAILED", "загрузка заказов ERP", err.Error())
			writeAdapterError(w, err)
			return
		}
		s.recordEvent("INBOUND", "ERP", "fetch_orders", "", "", "COMPLETED", fmt.Sprintf("получено заказов: %d", len(orders)), "")
		writeJSON(w, http.StatusOK, map[string]any{"items": orders, "total": len(orders)})
	})
	mux.HandleFunc("POST /api/v1/integrations/erp/material-receipt", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.MaterialReceiptRequest
		if err := decodeJSON(w, r, &req); err != nil {
			writeAdapterError(w, err)
			return
		}
		ack, err := s.erp.SyncMaterialReceipt(r.Context(), req)
		if err != nil {
			s.recordEvent("INBOUND", "ERP", "material_receipt", req.IdempotencyKey, req.CorrelationID, "FAILED", req.DeliveryNumber, err.Error())
			writeAdapterError(w, err)
			return
		}
		status := "COMPLETED"
		if ack.IdempotentReplay {
			status = "DUPLICATE"
		}
		s.recordEvent("INBOUND", "ERP", "material_receipt", req.IdempotencyKey, req.CorrelationID, status, ack.DocumentNumber, "")
		writeJSON(w, http.StatusOK, ack)
	})
	mux.HandleFunc("POST /api/v1/integrations/erp/goods-issue", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.GoodsIssueRequest
		if err := decodeJSON(w, r, &req); err != nil {
			writeAdapterError(w, err)
			return
		}
		ack, err := s.erp.PostGoodsIssue(r.Context(), req)
		if err != nil {
			s.recordEvent("OUTBOUND", "ERP", "goods_issue", req.IdempotencyKey, req.CorrelationID, "FAILED", req.OrderID, err.Error())
			writeAdapterError(w, err)
			return
		}
		status := "COMPLETED"
		if ack.IdempotentReplay {
			status = "DUPLICATE"
		}
		s.recordEvent("OUTBOUND", "ERP", "goods_issue", req.IdempotencyKey, req.CorrelationID, status, ack.ERPDocumentID, "")
		writeJSON(w, http.StatusOK, ack)
	})
	mux.HandleFunc("POST /api/v1/integrations/erp/confirm-batch", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.BatchConfirmationRequest
		if err := decodeJSON(w, r, &req); err != nil {
			writeAdapterError(w, err)
			return
		}
		ack, err := s.erp.PostBatchConfirmation(r.Context(), req)
		if err != nil {
			s.recordEvent("OUTBOUND", "ERP", "confirm_batch", req.IdempotencyKey, req.CorrelationID, "FAILED", req.BatchNumber, err.Error())
			writeAdapterError(w, err)
			return
		}
		status := "COMPLETED"
		if ack.IdempotentReplay {
			status = "DUPLICATE"
		}
		s.recordEvent("OUTBOUND", "ERP", "confirm_batch", req.IdempotencyKey, req.CorrelationID, status, ack.ERPDocumentID, "")
		writeJSON(w, http.StatusOK, ack)
	})

	// LIMS
	mux.HandleFunc("POST /api/v1/integrations/lims/samples", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.SampleAnalysisRequest
		if err := decodeJSON(w, r, &req); err != nil {
			writeAdapterError(w, err)
			return
		}
		ticket, err := s.lims.RequestSampleAnalysis(r.Context(), req)
		if err != nil {
			s.recordEvent("OUTBOUND", "LIMS", "request_sample", req.IdempotencyKey, req.CorrelationID, "FAILED", req.SampleCode, err.Error())
			writeAdapterError(w, err)
			return
		}
		s.recordEvent("OUTBOUND", "LIMS", "request_sample", req.IdempotencyKey, req.CorrelationID, "COMPLETED", ticket.TicketID, "")
		writeJSON(w, http.StatusCreated, ticket)
	})
	mux.HandleFunc("GET /api/v1/integrations/lims/coa", func(w http.ResponseWriter, r *http.Request) {
		lotNumber := strings.TrimSpace(r.URL.Query().Get("lot_number"))
		coa, err := s.lims.FetchCoA(r.Context(), lotNumber)
		if err != nil {
			s.recordEvent("INBOUND", "LIMS", "fetch_coa", "", "", "FAILED", lotNumber, err.Error())
			writeAdapterError(w, err)
			return
		}
		s.recordEvent("INBOUND", "LIMS", "fetch_coa", "", "", "COMPLETED", fmt.Sprintf("%s (%s)", coa.CoANumber, coa.Decision), "")
		writeJSON(w, http.StatusOK, coa)
	})
	mux.HandleFunc("POST /api/v1/integrations/lims/lot-status", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.LotStatusSyncRequest
		if err := decodeJSON(w, r, &req); err != nil {
			writeAdapterError(w, err)
			return
		}
		ack, err := s.lims.SyncLotStatus(r.Context(), req)
		if err != nil {
			s.recordEvent("OUTBOUND", "LIMS", "sync_lot_status", req.IdempotencyKey, "", "FAILED", req.LotNumber, err.Error())
			writeAdapterError(w, err)
			return
		}
		s.recordEvent("OUTBOUND", "LIMS", "sync_lot_status", req.IdempotencyKey, "", "COMPLETED", fmt.Sprintf("%s -> %s", ack.LotNumber, ack.QualityStatus), "")
		writeJSON(w, http.StatusOK, ack)
	})

	// Сериализация и агрегация «Честный ЗНАК» / МДЛП
	mux.HandleFunc("POST /api/v1/integrations/serialization/order", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.OrderCodesRequest
		if err := decodeJSON(w, r, &req); err != nil {
			writeAdapterError(w, err)
			return
		}
		res, err := s.serialization.OrderCodes(r.Context(), req)
		if err != nil {
			s.recordEvent("OUTBOUND", "SERIALIZATION", "order_codes", req.IdempotencyKey, req.CorrelationID, "FAILED", req.BatchNumber, err.Error())
			writeAdapterError(w, err)
			return
		}
		s.recordEvent("OUTBOUND", "SERIALIZATION", "order_codes", req.IdempotencyKey, req.CorrelationID, "COMPLETED", fmt.Sprintf("%s (%d кодов)", res.OrderID, len(res.Codes)), "")
		writeJSON(w, http.StatusCreated, res)
	})
	mux.HandleFunc("POST /api/v1/integrations/serialization/utilization", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.UtilizationReportRequest
		if err := decodeJSON(w, r, &req); err != nil {
			writeAdapterError(w, err)
			return
		}
		ack, err := s.serialization.ReportUtilization(r.Context(), req)
		if err != nil {
			s.recordEvent("OUTBOUND", "SERIALIZATION", "utilization", req.IdempotencyKey, "", "FAILED", req.BatchNumber, err.Error())
			writeAdapterError(w, err)
			return
		}
		s.recordEvent("OUTBOUND", "SERIALIZATION", "utilization", req.IdempotencyKey, "", "COMPLETED", ack.DocumentID, "")
		writeJSON(w, http.StatusOK, ack)
	})
	mux.HandleFunc("POST /api/v1/integrations/serialization/aggregate", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.AggregationReportRequest
		if err := decodeJSON(w, r, &req); err != nil {
			writeAdapterError(w, err)
			return
		}
		res, err := s.serialization.ReportAggregation(r.Context(), req)
		if err != nil {
			s.recordEvent("OUTBOUND", "SERIALIZATION", "aggregate", req.IdempotencyKey, req.CorrelationID, "FAILED", req.ParentSSCC, err.Error())
			writeAdapterError(w, err)
			return
		}
		s.recordEvent("OUTBOUND", "SERIALIZATION", "aggregate", req.IdempotencyKey, req.CorrelationID, "COMPLETED", fmt.Sprintf("%s (%d кодов)", res.ParentSSCC, res.AggregatedCount), "")
		writeJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("POST /api/v1/integrations/serialization/dropout", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.DropoutReportRequest
		if err := decodeJSON(w, r, &req); err != nil {
			writeAdapterError(w, err)
			return
		}
		ack, err := s.serialization.ReportDropout(r.Context(), req)
		if err != nil {
			s.recordEvent("OUTBOUND", "SERIALIZATION", "dropout", req.IdempotencyKey, "", "FAILED", req.BatchNumber, err.Error())
			writeAdapterError(w, err)
			return
		}
		s.recordEvent("OUTBOUND", "SERIALIZATION", "dropout", req.IdempotencyKey, "", "COMPLETED", ack.DocumentID, "")
		writeJSON(w, http.StatusOK, ack)
	})

	// Управление симуляторами регистрируется строго вне среды PROD (в PROD возвращает 404).
	if !strings.EqualFold(s.cfg.Env, "prod") && s.simSuite != nil {
		mux.HandleFunc("GET /api/v1/integrations/simulator/config", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{
				"env":       s.cfg.Env,
				"mode":      s.cfg.Mode,
				"simulator": true,
			})
		})
		mux.HandleFunc("POST /api/v1/integrations/simulator/config", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				System    string `json:"system"`
				Operation string `json:"operation"`
				Fault     bool   `json:"fault"`
				Message   string `json:"message,omitempty"`
			}
			if err := decodeJSON(w, r, &req); err != nil {
				writeAdapterError(w, err)
				return
			}
			switch strings.ToUpper(strings.TrimSpace(req.System)) {
			case "ERP":
				s.simSuite.ERP.InjectFault(req.Operation, req.Fault, req.Message)
			case "LIMS":
				s.simSuite.LIMS.InjectFault(req.Operation, req.Fault, req.Message)
			case "SERIALIZATION":
				s.simSuite.Serialization.InjectFault(req.Operation, req.Fault, req.Message)
			default:
				writeJSON(w, http.StatusBadRequest, map[string]string{"code": "BAD_REQUEST", "message": "неизвестная система: укажите ERP, LIMS или SERIALIZATION"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"system":    strings.ToUpper(strings.TrimSpace(req.System)),
				"operation": req.Operation,
				"fault":     req.Fault,
			})
		})
	}

	return mux
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxHubBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %w", adapters.ErrInvalidRequest, err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAdapterError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, adapters.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND", "message": err.Error()})
	case errors.Is(err, adapters.ErrDuplicateCode):
		writeJSON(w, http.StatusConflict, map[string]string{"code": "DUPLICATE_CODE", "message": err.Error()})
	case errors.Is(err, adapters.ErrInvalidCodeState):
		writeJSON(w, http.StatusConflict, map[string]string{"code": "INVALID_CODE_STATE", "message": err.Error()})
	case errors.Is(err, adapters.ErrInvalidRequest):
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "BAD_REQUEST", "message": err.Error()})
	case errors.Is(err, adapters.ErrNotConfigured):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "FAIL_CLOSED_NOT_CONFIGURED", "message": err.Error()})
	default:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "EXTERNAL_SYSTEM_UNAVAILABLE", "message": err.Error()})
	}
}
