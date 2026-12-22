// Пакет integrations реализует прикладной сервис взаимодействия ядра MES Core
// с интеграционным контуром integration-hub (ERP / SAP EWM, LIMS, «Честный ЗНАК» / МДЛП).
// В среде PROD работает строго в режиме LIVE (Fail-Closed при отсутствии MES_INTEGRATION_HUB_URL).
// В средах DEV/TEST допускается автономный режим SIMULATOR для проверки и развития платформы.
package integrations

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
)

const maxHubRespBytes = 4 << 20 // 4 MiB

// Mode задаёт режим интеграционного контура.
type Mode string

const (
	ModeLive      Mode = "LIVE"
	ModeSimulator Mode = "SIMULATOR"
)

// Типовые ошибки сервиса интеграций.
var (
	ErrSimulatorForbiddenInProd = errors.New("автономные симуляторы внешних систем программно запрещены в среде PROD")
	ErrFailClosedNotConfigured  = errors.New("адрес integration-hub не задан: операции интеграции заблокированы в режиме Fail-Closed")
	ErrExternalUnavailable      = errors.New("внешняя система или integration-hub недоступны")
	ErrInvalidInput             = errors.New("некорректные входные параметры интеграционного запроса")
	ErrNotFound                 = errors.New("запись не найдена во внешней системе")
	ErrConflict                 = errors.New("конфликт состояния или дублирование кода во внешней системе")
)

// Config — параметры инициализации сервиса интеграций в MES Core.
type Config struct {
	Env     string
	Mode    Mode
	HubURL  string
	Timeout time.Duration
}

// SystemStatus описывает состояние коннектора внешней системы.
type SystemStatus struct {
	System     string `json:"system"`
	Mode       string `json:"mode"`
	Configured bool   `json:"configured"`
	State      string `json:"state"`
}

// StatusResponse — сводный статус интеграционного контура.
type StatusResponse struct {
	Env     string         `json:"env"`
	Mode    Mode           `json:"mode"`
	HubURL  string         `json:"hub_url,omitempty"`
	Systems []SystemStatus `json:"systems"`
}

// IntegrationEvent — неизменяемая запись журнала интеграционных обменов.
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
	ActorLogin     string    `json:"actor_login"`
	CreatedAt      time.Time `json:"created_at"`
}

// ProductionOrder — производственный заказ из ERP / SAP.
type ProductionOrder struct {
	OrderID        string    `json:"order_id"`
	BatchNumber    string    `json:"batch_number"`
	ProductCode    string    `json:"product_code"`
	ProductName    string    `json:"product_name"`
	RecipeCode     string    `json:"recipe_code"`
	PlannedSizeMg  int64     `json:"planned_size_mg"`
	Unit           string    `json:"unit"`
	Status         string    `json:"status"`
	PlannedStartAt time.Time `json:"planned_start_at"`
}

// GoodsIssueRequest — списание сырья в ERP / SAP EWM.
type GoodsIssueRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	CorrelationID  string `json:"correlation_id,omitempty"`
	OrderID        string `json:"order_id"`
	BatchNumber    string `json:"batch_number"`
	MaterialCode   string `json:"material_code"`
	HUCode         string `json:"hu_code"`
	QuantityMg     int64  `json:"quantity_mg"`
}

// BatchConfirmationRequest — подтверждение выпуска серии в ERP / SAP.
type BatchConfirmationRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	CorrelationID  string `json:"correlation_id,omitempty"`
	OrderID        string `json:"order_id"`
	BatchNumber    string `json:"batch_number"`
	ProductCode    string `json:"product_code"`
	YieldMg        int64  `json:"yield_mg"`
	Decision       string `json:"decision"`
	QAReleaseID    string `json:"qa_release_id,omitempty"`
}

// ERPTransactionAck — подтверждение транзакции ERP.
type ERPTransactionAck struct {
	ERPDocumentID    string    `json:"erp_document_id"`
	Status           string    `json:"status"`
	IdempotentReplay bool      `json:"idempotent_replay"`
	PostedAt         time.Time `json:"posted_at"`
}

// SampleAnalysisRequest — заявка в LIMS на лабораторный анализ пробы.
type SampleAnalysisRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	CorrelationID  string `json:"correlation_id,omitempty"`
	SampleCode     string `json:"sample_code"`
	BatchNumber    string `json:"batch_number"`
	LotNumber      string `json:"lot_number"`
	MaterialCode   string `json:"material_code"`
	AnalysisType   string `json:"analysis_type"`
}

// SampleAnalysisTicket — зарегистрированная заявка пробы в LIMS.
type SampleAnalysisTicket struct {
	TicketID         string    `json:"ticket_id"`
	SampleCode       string    `json:"sample_code"`
	LotNumber        string    `json:"lot_number"`
	Status           string    `json:"status"`
	IdempotentReplay bool      `json:"idempotent_replay"`
	RegisteredAt     time.Time `json:"registered_at"`
}

// CertificateOfAnalysis — сертификат анализа CoA из LIMS.
type CertificateOfAnalysis struct {
	CoANumber       string    `json:"coa_number"`
	LotNumber       string    `json:"lot_number"`
	MaterialCode    string    `json:"material_code"`
	AssayPercent    float64   `json:"assay_percent"`
	MoisturePercent float64   `json:"moisture_percent"`
	Decision        string    `json:"decision"`
	OOSReason       string    `json:"oos_reason,omitempty"`
	Analyst         string    `json:"analyst"`
	ApprovedAt      time.Time `json:"approved_at"`
}

// SerializationCode — единица маркировки GS1 SGTIN.
type SerializationCode struct {
	SGTIN          string    `json:"sgtin"`
	GTIN           string    `json:"gtin"`
	SerialNumber   string    `json:"serial_number"`
	BatchNumber    string    `json:"batch_number"`
	Status         string    `json:"status"`
	ParentSSCC     string    `json:"parent_sscc,omitempty"`
	ContainerLevel string    `json:"container_level,omitempty"`
	DropoutReason  string    `json:"dropout_reason,omitempty"`
	IssuedAt       time.Time `json:"issued_at"`
}

// OrderCodesRequest — запрос эмиссии кодов маркировки SGTIN.
type OrderCodesRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	CorrelationID  string `json:"correlation_id,omitempty"`
	GTIN           string `json:"gtin"`
	BatchNumber    string `json:"batch_number"`
	Quantity       int    `json:"quantity"`
}

// OrderCodesResult — результат эмиссии SGTIN.
type OrderCodesResult struct {
	OrderID          string              `json:"order_id"`
	GTIN             string              `json:"gtin"`
	BatchNumber      string              `json:"batch_number"`
	Codes            []SerializationCode `json:"codes"`
	IdempotentReplay bool                `json:"idempotent_replay"`
	IssuedAt         time.Time           `json:"issued_at"`
}

// AggregationReportRequest — агрегация кодов в транспортный короб/паллету SSCC.
type AggregationReportRequest struct {
	IdempotencyKey string   `json:"idempotency_key"`
	CorrelationID  string   `json:"correlation_id,omitempty"`
	BatchNumber    string   `json:"batch_number"`
	ParentSSCC     string   `json:"parent_sscc"`
	ContainerLevel string   `json:"container_level"`
	ChildCodes     []string `json:"child_codes"`
}

// AggregationResult — подтверждение агрегации в SSCC.
type AggregationResult struct {
	DocumentID       string    `json:"document_id"`
	ParentSSCC       string    `json:"parent_sscc"`
	ContainerLevel   string    `json:"container_level"`
	AggregatedCount  int       `json:"aggregated_count"`
	IdempotentReplay bool      `json:"idempotent_replay"`
	ProcessedAt      time.Time `json:"processed_at"`
}

// DropoutReportRequest — отбраковка кодов маркировки.
type DropoutReportRequest struct {
	IdempotencyKey string   `json:"idempotency_key"`
	BatchNumber    string   `json:"batch_number"`
	SGTINs         []string `json:"sgtins"`
	Reason         string   `json:"reason"`
}

// SerializationAck — подтверждение операции сериализации.
type SerializationAck struct {
	DocumentID       string    `json:"document_id"`
	ProcessedCount   int       `json:"processed_count"`
	Status           string    `json:"status"`
	IdempotentReplay bool      `json:"idempotent_replay"`
	ProcessedAt      time.Time `json:"processed_at"`
}

// Service координирует интеграции с ERP, LIMS и «Честный ЗНАК» / МДЛП,
// ведёт неизменяемый журнал integration_events и дублирует аудит в audit_trail.
type Service struct {
	cfg        Config
	audit      *audit.Service
	httpClient *http.Client
	hubURL     string
	sim        *localSimulator

	mu     sync.RWMutex
	events []IntegrationEvent
	store  Store
}

// NewService создаёт сервис интеграций с проверкой PROD-ограничений.
func NewService(cfg Config, auditSvc *audit.Service) (*Service, error) {
	if auditSvc == nil {
		return nil, errors.New("audit.Service обязателен для сервиса интеграций")
	}
	env := strings.ToLower(strings.TrimSpace(cfg.Env))
	if env == "" {
		env = "dev"
	}
	cfg.Env = env

	hubURL := strings.TrimRight(strings.TrimSpace(cfg.HubURL), "/")
	if cfg.Mode == "" {
		if hubURL != "" || env == "prod" {
			cfg.Mode = ModeLive
		} else {
			cfg.Mode = ModeSimulator
		}
	}

	if env == "prod" && cfg.Mode == ModeSimulator {
		return nil, ErrSimulatorForbiddenInProd
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	cfg.Timeout = timeout

	s := &Service{
		cfg:   cfg,
		audit: auditSvc,
	}

	if cfg.Mode == ModeSimulator {
		s.sim = newLocalSimulator()
		return s, nil
	}

	if hubURL != "" {
		u, err := url.Parse(hubURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("%w: некорректный MES_INTEGRATION_HUB_URL %q", ErrInvalidInput, hubURL)
		}
		if env == "prod" && u.Scheme != "https" {
			return nil, fmt.Errorf("%w: в среде PROD адрес MES_INTEGRATION_HUB_URL обязан использовать схему https://", ErrInvalidInput)
		}
		s.hubURL = hubURL
		s.httpClient = &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13},
			},
		}
	}
	return s, nil
}

// Status возвращает текущий статус коннекторов и режима работы.
func (s *Service) Status() StatusResponse {
	configured := s.sim != nil || s.hubURL != ""
	state := "FAIL_CLOSED_UNCONFIGURED"
	if configured {
		if s.cfg.Mode == ModeSimulator {
			state = "SIMULATOR_READY"
		} else {
			state = "LIVE_CONNECTED"
		}
	}
	return StatusResponse{
		Env:    s.cfg.Env,
		Mode:   s.cfg.Mode,
		HubURL: s.hubURL,
		Systems: []SystemStatus{
			{System: "ERP", Mode: string(s.cfg.Mode), Configured: configured, State: state},
			{System: "LIMS", Mode: string(s.cfg.Mode), Configured: configured, State: state},
			{System: "SERIALIZATION", Mode: string(s.cfg.Mode), Configured: configured, State: state},
		},
	}
}

// ListEvents возвращает журнал событий интеграционного контура.
func (s *Service) ListEvents(system string) []IntegrationEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	filter := strings.ToUpper(strings.TrimSpace(system))
	out := make([]IntegrationEvent, 0, len(s.events))
	for _, ev := range s.events {
		if filter != "" && ev.System != filter {
			continue
		}
		out = append(out, ev)
	}
	return out
}

func (s *Service) record(ctx context.Context, p auth.Principal, dir, sys, op, idem, corr, status, summary, errMsg string) {
	ev := IntegrationEvent{
		Direction:      dir,
		System:         sys,
		Operation:      op,
		IdempotencyKey: idem,
		CorrelationID:  corr,
		Status:         status,
		Summary:        summary,
		ErrorMessage:   errMsg,
		ActorLogin:     p.Login,
		CreatedAt:      time.Now().UTC(),
	}
	s.mu.Lock()
	if s.store != nil {
		if id, err := s.store.AppendIntegrationEvent(ctx, ev); err == nil && id > 0 {
			ev.ID = id
		}
	}
	if ev.ID == 0 {
		ev.ID = int64(len(s.events) + 1)
	}
	s.events = append(s.events, ev)
	s.mu.Unlock()

	_, _ = s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  p.ID,
		ActorLogin: p.Login,
		ActorRole:  string(p.PrimaryRole()),
		TerminalID: p.TerminalID,
		ClientIP:   p.ClientIP,
		Action:     fmt.Sprintf("INTEGRATION_%s_%s_%s", sys, strings.ToUpper(op), status),
		EntityType: "INTEGRATION_" + sys,
		EntityID:   idem,
		Reason:     summary,
	})
}

func (s *Service) doHubJSON(ctx context.Context, method, path string, reqBody, dst any) error {
	if s.httpClient == nil || s.hubURL == "" {
		return ErrFailClosedNotConfigured
	}
	var reader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidInput, err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.hubURL+path, reader)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrExternalUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHubRespBytes))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrExternalUnavailable, err)
	}
	if resp.StatusCode >= 400 {
		var apiErr struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &apiErr)
		msg := apiErr.Message
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		switch resp.StatusCode {
		case http.StatusBadRequest:
			return fmt.Errorf("%w: %s", ErrInvalidInput, msg)
		case http.StatusNotFound:
			return fmt.Errorf("%w: %s", ErrNotFound, msg)
		case http.StatusConflict:
			return fmt.Errorf("%w: %s", ErrConflict, msg)
		default:
			return fmt.Errorf("%w: HTTP %d: %s", ErrExternalUnavailable, resp.StatusCode, msg)
		}
	}
	if dst != nil && len(data) > 0 {
		if err := json.Unmarshal(data, dst); err != nil {
			return fmt.Errorf("%w: %w", ErrExternalUnavailable, err)
		}
	}
	return nil
}

// FetchERPOrders загружает производственные заказы из ERP / SAP.
func (s *Service) FetchERPOrders(ctx context.Context, p auth.Principal) ([]ProductionOrder, error) {
	var (
		orders []ProductionOrder
		err    error
	)
	if s.sim != nil {
		orders = s.sim.fetchOrders()
	} else {
		var resp struct {
			Items []ProductionOrder `json:"items"`
		}
		err = s.doHubJSON(ctx, http.MethodGet, "/api/v1/integrations/erp/orders", nil, &resp)
		orders = resp.Items
	}
	if err != nil {
		s.record(ctx, p, "INBOUND", "ERP", "fetch_orders", "", "", "FAILED", "загрузка заказов ERP", err.Error())
		return nil, err
	}
	s.record(ctx, p, "INBOUND", "ERP", "fetch_orders", "", "", "COMPLETED", fmt.Sprintf("загружено заказов ERP: %d", len(orders)), "")
	return orders, nil
}

// PostGoodsIssueToERP передаёт списание сырья в ERP / SAP EWM.
func (s *Service) PostGoodsIssueToERP(ctx context.Context, p auth.Principal, req GoodsIssueRequest) (ERPTransactionAck, error) {
	var (
		ack ERPTransactionAck
		err error
	)
	if s.sim != nil {
		ack, err = s.sim.postGoodsIssue(req)
	} else {
		err = s.doHubJSON(ctx, http.MethodPost, "/api/v1/integrations/erp/goods-issue", req, &ack)
	}
	if err != nil {
		s.record(ctx, p, "OUTBOUND", "ERP", "goods_issue", req.IdempotencyKey, req.CorrelationID, "FAILED", req.OrderID, err.Error())
		return ERPTransactionAck{}, err
	}
	st := "COMPLETED"
	if ack.IdempotentReplay {
		st = "DUPLICATE"
	}
	s.record(ctx, p, "OUTBOUND", "ERP", "goods_issue", req.IdempotencyKey, req.CorrelationID, st, ack.ERPDocumentID, "")
	return ack, nil
}

// ConfirmBatchToERP передаёт подтверждение выпуска готовой серии в ERP / SAP.
func (s *Service) ConfirmBatchToERP(ctx context.Context, p auth.Principal, req BatchConfirmationRequest) (ERPTransactionAck, error) {
	var (
		ack ERPTransactionAck
		err error
	)
	if s.sim != nil {
		ack, err = s.sim.confirmBatch(req)
	} else {
		err = s.doHubJSON(ctx, http.MethodPost, "/api/v1/integrations/erp/confirm-batch", req, &ack)
	}
	if err != nil {
		s.record(ctx, p, "OUTBOUND", "ERP", "confirm_batch", req.IdempotencyKey, req.CorrelationID, "FAILED", req.BatchNumber, err.Error())
		return ERPTransactionAck{}, err
	}
	st := "COMPLETED"
	if ack.IdempotentReplay {
		st = "DUPLICATE"
	}
	s.record(ctx, p, "OUTBOUND", "ERP", "confirm_batch", req.IdempotencyKey, req.CorrelationID, st, ack.ERPDocumentID, "")
	return ack, nil
}

// RequestLIMSSample регистрирует заявку на лабораторный анализ пробы в LIMS.
func (s *Service) RequestLIMSSample(ctx context.Context, p auth.Principal, req SampleAnalysisRequest) (SampleAnalysisTicket, error) {
	var (
		ticket SampleAnalysisTicket
		err    error
	)
	if s.sim != nil {
		ticket, err = s.sim.requestSample(req)
	} else {
		err = s.doHubJSON(ctx, http.MethodPost, "/api/v1/integrations/lims/samples", req, &ticket)
	}
	if err != nil {
		s.record(ctx, p, "OUTBOUND", "LIMS", "request_sample", req.IdempotencyKey, req.CorrelationID, "FAILED", req.SampleCode, err.Error())
		return SampleAnalysisTicket{}, err
	}
	s.record(ctx, p, "OUTBOUND", "LIMS", "request_sample", req.IdempotencyKey, req.CorrelationID, "COMPLETED", ticket.TicketID, "")
	return ticket, nil
}

// FetchLIMSCoA получает сертификат анализа CoA по партии из LIMS.
func (s *Service) FetchLIMSCoA(ctx context.Context, p auth.Principal, lotNumber string) (CertificateOfAnalysis, error) {
	var (
		coa CertificateOfAnalysis
		err error
	)
	if s.sim != nil {
		coa, err = s.sim.fetchCoA(lotNumber)
	} else {
		err = s.doHubJSON(ctx, http.MethodGet, "/api/v1/integrations/lims/coa?lot_number="+url.QueryEscape(strings.TrimSpace(lotNumber)), nil, &coa)
	}
	if err != nil {
		s.record(ctx, p, "INBOUND", "LIMS", "fetch_coa", lotNumber, "", "FAILED", lotNumber, err.Error())
		return CertificateOfAnalysis{}, err
	}
	s.record(ctx, p, "INBOUND", "LIMS", "fetch_coa", lotNumber, "", "COMPLETED", fmt.Sprintf("%s (%s, активность %.2f%%)", coa.CoANumber, coa.Decision, coa.AssayPercent), "")
	return coa, nil
}

// OrderSerializationCodes заказывает эмиссию кодов маркировки GS1 SGTIN.
func (s *Service) OrderSerializationCodes(ctx context.Context, p auth.Principal, req OrderCodesRequest) (OrderCodesResult, error) {
	var (
		res OrderCodesResult
		err error
	)
	if s.sim != nil {
		res, err = s.sim.orderCodes(req)
	} else {
		err = s.doHubJSON(ctx, http.MethodPost, "/api/v1/integrations/serialization/order", req, &res)
	}
	if err != nil {
		s.record(ctx, p, "OUTBOUND", "SERIALIZATION", "order_codes", req.IdempotencyKey, req.CorrelationID, "FAILED", req.BatchNumber, err.Error())
		return OrderCodesResult{}, err
	}
	s.mu.RLock()
	st := s.store
	s.mu.RUnlock()
	if st != nil {
		for _, c := range res.Codes {
			_ = st.SaveSerializationCode(ctx, c)
		}
	}
	s.record(ctx, p, "OUTBOUND", "SERIALIZATION", "order_codes", req.IdempotencyKey, req.CorrelationID, "COMPLETED", fmt.Sprintf("%s (%d кодов)", res.OrderID, len(res.Codes)), "")
	return res, nil
}

// AggregateSerializationCodes агрегирует коды SGTIN в транспортный короб или паллету SSCC.
func (s *Service) AggregateSerializationCodes(ctx context.Context, p auth.Principal, req AggregationReportRequest) (AggregationResult, error) {
	var (
		res AggregationResult
		err error
	)
	if s.sim != nil {
		res, err = s.sim.aggregate(req)
	} else {
		err = s.doHubJSON(ctx, http.MethodPost, "/api/v1/integrations/serialization/aggregate", req, &res)
	}
	if err != nil {
		s.record(ctx, p, "OUTBOUND", "SERIALIZATION", "aggregate", req.IdempotencyKey, req.CorrelationID, "FAILED", req.ParentSSCC, err.Error())
		return AggregationResult{}, err
	}
	s.record(ctx, p, "OUTBOUND", "SERIALIZATION", "aggregate", req.IdempotencyKey, req.CorrelationID, "COMPLETED", fmt.Sprintf("%s (%d кодов)", res.ParentSSCC, res.AggregatedCount), "")
	return res, nil
}

// DropoutSerializationCodes фиксирует отбраковку кодов маркировки.
func (s *Service) DropoutSerializationCodes(ctx context.Context, p auth.Principal, req DropoutReportRequest) (SerializationAck, error) {
	var (
		ack SerializationAck
		err error
	)
	if s.sim != nil {
		ack, err = s.sim.dropout(req)
	} else {
		err = s.doHubJSON(ctx, http.MethodPost, "/api/v1/integrations/serialization/dropout", req, &ack)
	}
	if err != nil {
		s.record(ctx, p, "OUTBOUND", "SERIALIZATION", "dropout", req.IdempotencyKey, "", "FAILED", req.BatchNumber, err.Error())
		return SerializationAck{}, err
	}
	s.record(ctx, p, "OUTBOUND", "SERIALIZATION", "dropout", req.IdempotencyKey, "", "COMPLETED", ack.DocumentID, "")
	return ack, nil
}

// localSimulator — встроенный автономный симулятор ERP / LIMS / МДЛП для DEV/TEST (программно запрещён в PROD).
type localSimulator struct {
	mu         sync.RWMutex
	orders     []ProductionOrder
	erpTx      map[string]ERPTransactionAck
	coas       map[string]CertificateOfAnalysis
	tickets    map[string]SampleAnalysisTicket
	codes      map[string]SerializationCode
	codeOrders map[string]OrderCodesResult
	aggregates map[string]AggregationResult
	dropouts   map[string]SerializationAck
	seq        int64
	serialSeq  int64
}

func newLocalSimulator() *localSimulator {
	now := time.Now().UTC()
	return &localSimulator{
		orders: []ProductionOrder{
			{
				OrderID:        "PO-2026-001",
				BatchNumber:    "B-2026-041",
				ProductCode:    "PRD-PARA-500",
				ProductName:    "Парацетамол таблетки 500 мг",
				RecipeCode:     "MBR-PARA-500",
				PlannedSizeMg:  50000000,
				Unit:           "mg",
				Status:         "RELEASED_TO_MES",
				PlannedStartAt: now.Add(2 * time.Hour),
			},
			{
				OrderID:        "PO-2026-002",
				BatchNumber:    "B-2026-042",
				ProductCode:    "PRD-IBU-200",
				ProductName:    "Ибупрофен таблетки 200 мг",
				RecipeCode:     "MBR-IBU-200",
				PlannedSizeMg:  25000000,
				Unit:           "mg",
				Status:         "RELEASED_TO_MES",
				PlannedStartAt: now.Add(6 * time.Hour),
			},
		},
		erpTx: make(map[string]ERPTransactionAck),
		coas: map[string]CertificateOfAnalysis{
			"LOT-API-001": {
				CoANumber:       "COA-2026-0001",
				LotNumber:       "LOT-API-001",
				MaterialCode:    "API-PARA",
				AssayPercent:    98.50,
				MoisturePercent: 0.42,
				Decision:        "PASS",
				Analyst:         "Иванова Е.С. (ОКК)",
				ApprovedAt:      now.Add(-24 * time.Hour),
			},
			"LOT-EXC-001": {
				CoANumber:       "COA-2026-0002",
				LotNumber:       "LOT-EXC-001",
				MaterialCode:    "EXC-MCC",
				AssayPercent:    99.80,
				MoisturePercent: 1.15,
				Decision:        "PASS",
				Analyst:         "Иванова Е.С. (ОКК)",
				ApprovedAt:      now.Add(-18 * time.Hour),
			},
			"LOT-OOS-999": {
				CoANumber:       "COA-2026-0999",
				LotNumber:       "LOT-OOS-999",
				MaterialCode:    "API-PARA",
				AssayPercent:    87.20,
				MoisturePercent: 4.80,
				Decision:        "FAIL",
				OOSReason:       "Количественное содержание действующего вещества ниже спецификации (норма 98.0–102.0%); превышение влажности",
				Analyst:         "Петров А.В. (ОКК)",
				ApprovedAt:      now.Add(-6 * time.Hour),
			},
		},
		tickets:    make(map[string]SampleAnalysisTicket),
		codes:      make(map[string]SerializationCode),
		codeOrders: make(map[string]OrderCodesResult),
		aggregates: make(map[string]AggregationResult),
		dropouts:   make(map[string]SerializationAck),
	}
}

func (l *localSimulator) fetchOrders() []ProductionOrder {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]ProductionOrder, len(l.orders))
	copy(out, l.orders)
	return out
}

func (l *localSimulator) postGoodsIssue(req GoodsIssueRequest) (ERPTransactionAck, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if strings.TrimSpace(req.IdempotencyKey) == "" || strings.TrimSpace(req.OrderID) == "" || strings.TrimSpace(req.HUCode) == "" || req.QuantityMg <= 0 {
		return ERPTransactionAck{}, fmt.Errorf("%w: обязательны idempotency_key, order_id, hu_code и quantity_mg > 0", ErrInvalidInput)
	}
	if prev, ok := l.erpTx["gi:"+req.IdempotencyKey]; ok {
		prev.IdempotentReplay = true
		return prev, nil
	}
	l.seq++
	ack := ERPTransactionAck{
		ERPDocumentID: fmt.Sprintf("SAP-GI-%06d", l.seq),
		Status:        "POSTED",
		PostedAt:      time.Now().UTC(),
	}
	l.erpTx["gi:"+req.IdempotencyKey] = ack
	return ack, nil
}

func (l *localSimulator) confirmBatch(req BatchConfirmationRequest) (ERPTransactionAck, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if strings.TrimSpace(req.IdempotencyKey) == "" || strings.TrimSpace(req.OrderID) == "" || strings.TrimSpace(req.BatchNumber) == "" || req.YieldMg <= 0 {
		return ERPTransactionAck{}, fmt.Errorf("%w: обязательны idempotency_key, order_id, batch_number и yield_mg > 0", ErrInvalidInput)
	}
	if prev, ok := l.erpTx["bc:"+req.IdempotencyKey]; ok {
		prev.IdempotentReplay = true
		return prev, nil
	}
	l.seq++
	ack := ERPTransactionAck{
		ERPDocumentID: fmt.Sprintf("SAP-CNF-%06d", l.seq),
		Status:        "CONFIRMED",
		PostedAt:      time.Now().UTC(),
	}
	l.erpTx["bc:"+req.IdempotencyKey] = ack
	for i := range l.orders {
		if l.orders[i].OrderID == req.OrderID {
			l.orders[i].Status = "CONFIRMED"
		}
	}
	return ack, nil
}

func (l *localSimulator) requestSample(req SampleAnalysisRequest) (SampleAnalysisTicket, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if strings.TrimSpace(req.IdempotencyKey) == "" || strings.TrimSpace(req.SampleCode) == "" || strings.TrimSpace(req.LotNumber) == "" {
		return SampleAnalysisTicket{}, fmt.Errorf("%w: обязательны idempotency_key, sample_code и lot_number", ErrInvalidInput)
	}
	if prev, ok := l.tickets[req.IdempotencyKey]; ok {
		prev.IdempotentReplay = true
		return prev, nil
	}
	l.seq++
	t := SampleAnalysisTicket{
		TicketID:     fmt.Sprintf("LIMS-SMP-%06d", l.seq),
		SampleCode:   req.SampleCode,
		LotNumber:    req.LotNumber,
		Status:       "REGISTERED",
		RegisteredAt: time.Now().UTC(),
	}
	l.tickets[req.IdempotencyKey] = t
	return t, nil
}

func (l *localSimulator) fetchCoA(lotNumber string) (CertificateOfAnalysis, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	key := strings.TrimSpace(lotNumber)
	if key == "" {
		return CertificateOfAnalysis{}, fmt.Errorf("%w: номер партии обязателен", ErrInvalidInput)
	}
	coa, ok := l.coas[key]
	if !ok {
		return CertificateOfAnalysis{}, fmt.Errorf("%w: сертификат анализа для партии %q не найден", ErrNotFound, key)
	}
	return coa, nil
}

func (l *localSimulator) orderCodes(req OrderCodesRequest) (OrderCodesResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	gtin := strings.TrimSpace(req.GTIN)
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(gtin) != 14 || strings.TrimSpace(req.BatchNumber) == "" || req.Quantity <= 0 || req.Quantity > 10000 {
		return OrderCodesResult{}, fmt.Errorf("%w: обязательны idempotency_key, GTIN (14 цифр), batch_number и quantity 1..10000", ErrInvalidInput)
	}
	if prev, ok := l.codeOrders[req.IdempotencyKey]; ok {
		prev.IdempotentReplay = true
		return prev, nil
	}
	l.seq++
	now := time.Now().UTC()
	codes := make([]SerializationCode, 0, req.Quantity)
	for i := 0; i < req.Quantity; i++ {
		l.serialSeq++
		serial := fmt.Sprintf("MES%010d", l.serialSeq)
		sgtin := fmt.Sprintf("01%s21%s", gtin, serial)
		if _, dup := l.codes[sgtin]; dup {
			return OrderCodesResult{}, fmt.Errorf("%w: дубликат %s", ErrConflict, sgtin)
		}
		code := SerializationCode{
			SGTIN:        sgtin,
			GTIN:         gtin,
			SerialNumber: serial,
			BatchNumber:  req.BatchNumber,
			Status:       "ORDERED",
			IssuedAt:     now,
		}
		l.codes[sgtin] = code
		codes = append(codes, code)
	}
	res := OrderCodesResult{
		OrderID:     fmt.Sprintf("MDLP-ORD-%06d", l.seq),
		GTIN:        gtin,
		BatchNumber: req.BatchNumber,
		Codes:       codes,
		IssuedAt:    now,
	}
	l.codeOrders[req.IdempotencyKey] = res
	return res, nil
}

func (l *localSimulator) aggregate(req AggregationReportRequest) (AggregationResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	sscc := strings.TrimSpace(req.ParentSSCC)
	level := strings.ToUpper(strings.TrimSpace(req.ContainerLevel))
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(sscc) < 18 || (level != "CASE" && level != "PALLET") || len(req.ChildCodes) == 0 {
		return AggregationResult{}, fmt.Errorf("%w: обязательны idempotency_key, parent_sscc (>=18 символов), container_level (CASE/PALLET) и child_codes", ErrInvalidInput)
	}
	if prev, ok := l.aggregates[req.IdempotencyKey]; ok {
		prev.IdempotentReplay = true
		return prev, nil
	}
	seen := make(map[string]struct{}, len(req.ChildCodes))
	for _, code := range req.ChildCodes {
		if _, dup := seen[code]; dup {
			return AggregationResult{}, fmt.Errorf("%w: дубликат %s в запросе агрегации", ErrConflict, code)
		}
		seen[code] = struct{}{}
		rec, ok := l.codes[code]
		if !ok {
			return AggregationResult{}, fmt.Errorf("%w: код %s не найден", ErrNotFound, code)
		}
		if rec.Status == "DROPPED_OUT" {
			return AggregationResult{}, fmt.Errorf("%w: отбракованный код %s нельзя агрегировать", ErrConflict, code)
		}
		if rec.Status == "AGGREGATED" {
			return AggregationResult{}, fmt.Errorf("%w: код %s уже агрегирован в %s", ErrConflict, code, rec.ParentSSCC)
		}
	}
	for _, code := range req.ChildCodes {
		rec := l.codes[code]
		rec.Status = "AGGREGATED"
		rec.ParentSSCC = sscc
		rec.ContainerLevel = level
		l.codes[code] = rec
	}
	l.seq++
	res := AggregationResult{
		DocumentID:      fmt.Sprintf("MDLP-AGG-%06d", l.seq),
		ParentSSCC:      sscc,
		ContainerLevel:  level,
		AggregatedCount: len(req.ChildCodes),
		ProcessedAt:     time.Now().UTC(),
	}
	l.aggregates[req.IdempotencyKey] = res
	return res, nil
}

func (l *localSimulator) dropout(req DropoutReportRequest) (SerializationAck, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.SGTINs) == 0 || strings.TrimSpace(req.Reason) == "" {
		return SerializationAck{}, fmt.Errorf("%w: обязательны idempotency_key, sgtins и reason", ErrInvalidInput)
	}
	if prev, ok := l.dropouts[req.IdempotencyKey]; ok {
		prev.IdempotentReplay = true
		return prev, nil
	}
	for _, sgtin := range req.SGTINs {
		rec, ok := l.codes[sgtin]
		if !ok {
			return SerializationAck{}, fmt.Errorf("%w: код %s не найден", ErrNotFound, sgtin)
		}
		if rec.Status == "DROPPED_OUT" {
			return SerializationAck{}, fmt.Errorf("%w: код %s уже отбракован", ErrConflict, sgtin)
		}
	}
	for _, sgtin := range req.SGTINs {
		rec := l.codes[sgtin]
		rec.Status = "DROPPED_OUT"
		rec.DropoutReason = req.Reason
		l.codes[sgtin] = rec
	}
	l.seq++
	ack := SerializationAck{
		DocumentID:     fmt.Sprintf("MDLP-DRP-%06d", l.seq),
		ProcessedCount: len(req.SGTINs),
		Status:         "DROPPED_OUT",
		ProcessedAt:    time.Now().UTC(),
	}
	l.dropouts[req.IdempotencyKey] = ack
	return ack, nil
}
