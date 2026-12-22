// Пакет simulators реализует автономные симуляторы внешних корпоративных систем
// (ERP / SAP EWM, LIMS, «Честный ЗНАК» / МДЛП) для автономной проверки и развития MES_Pharma.
// Программно запрещён к запуску в среде PROD (MES_ENV=prod).
package simulators

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/integration-hub/internal/adapters"
)

const maxSimBodyBytes = 1 << 20 // 1 MiB

// ValidateSimulatorAllowed программно блокирует создание симуляторов в среде PROD.
func ValidateSimulatorAllowed(env string) error {
	if strings.EqualFold(strings.TrimSpace(env), "prod") {
		return adapters.ErrSimulatorForbiddenInProd
	}
	return nil
}

// FaultConfig задаёт управляемую инъекцию сбоев для тестирования отказоустойчивости.
type FaultConfig struct {
	Enabled bool   `json:"enabled"`
	Message string `json:"message,omitempty"`
}

// ERPSimulator — автономный симулятор ERP / SAP EWM с идемпотентностью и инъекцией сбоев.
type ERPSimulator struct {
	mu           sync.RWMutex
	orders       []adapters.ProductionOrder
	receipts     map[string]adapters.MaterialReceiptAck
	transactions map[string]adapters.ERPTransactionAck
	faults       map[string]FaultConfig
	seq          int64
}

// NewERPSimulator создаёт симулятор ERP с предзаполненными производственными заказами.
func NewERPSimulator(env string) (*ERPSimulator, error) {
	if err := ValidateSimulatorAllowed(env); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	return &ERPSimulator{
		orders: []adapters.ProductionOrder{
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
		receipts:     make(map[string]adapters.MaterialReceiptAck),
		transactions: make(map[string]adapters.ERPTransactionAck),
		faults:       make(map[string]FaultConfig),
	}, nil
}

// InjectFault включает или отключает искусственный сбой для операции ERP.
func (s *ERPSimulator) InjectFault(operation string, enabled bool, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !enabled {
		delete(s.faults, operation)
		return
	}
	if strings.TrimSpace(message) == "" {
		message = "искусственный сбой симулятора ERP"
	}
	s.faults[operation] = FaultConfig{Enabled: true, Message: message}
}

func (s *ERPSimulator) checkFaultLocked(operation string) error {
	if f, ok := s.faults[operation]; ok && f.Enabled {
		return fmt.Errorf("%w: %s", adapters.ErrSystemUnavailable, f.Message)
	}
	return nil
}

func (s *ERPSimulator) FetchProductionOrders(_ context.Context) ([]adapters.ProductionOrder, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.checkFaultLocked("fetch_orders"); err != nil {
		return nil, err
	}
	out := make([]adapters.ProductionOrder, len(s.orders))
	copy(out, s.orders)
	return out, nil
}

func (s *ERPSimulator) SyncMaterialReceipt(_ context.Context, req adapters.MaterialReceiptRequest) (adapters.MaterialReceiptAck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkFaultLocked("material_receipt"); err != nil {
		return adapters.MaterialReceiptAck{}, err
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || strings.TrimSpace(req.DeliveryNumber) == "" || strings.TrimSpace(req.MaterialCode) == "" || req.QuantityMg <= 0 {
		return adapters.MaterialReceiptAck{}, fmt.Errorf("%w: обязательны idempotency_key, delivery_number, material_code и quantity_mg > 0", adapters.ErrInvalidRequest)
	}
	if prev, exists := s.receipts[req.IdempotencyKey]; exists {
		prev.IdempotentReplay = true
		return prev, nil
	}
	s.seq++
	ack := adapters.MaterialReceiptAck{
		DocumentNumber: fmt.Sprintf("EWM-GR-%06d", s.seq),
		DeliveryNumber: req.DeliveryNumber,
		AcceptedHUs:    len(req.HUCodes),
		ProcessedAt:    time.Now().UTC(),
	}
	s.receipts[req.IdempotencyKey] = ack
	return ack, nil
}

func (s *ERPSimulator) PostGoodsIssue(_ context.Context, req adapters.GoodsIssueRequest) (adapters.ERPTransactionAck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkFaultLocked("goods_issue"); err != nil {
		return adapters.ERPTransactionAck{}, err
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || strings.TrimSpace(req.OrderID) == "" || strings.TrimSpace(req.HUCode) == "" || req.QuantityMg <= 0 {
		return adapters.ERPTransactionAck{}, fmt.Errorf("%w: обязательны idempotency_key, order_id, hu_code и quantity_mg > 0", adapters.ErrInvalidRequest)
	}
	if prev, exists := s.transactions["gi:"+req.IdempotencyKey]; exists {
		prev.IdempotentReplay = true
		return prev, nil
	}
	s.seq++
	ack := adapters.ERPTransactionAck{
		ERPDocumentID: fmt.Sprintf("SAP-GI-%06d", s.seq),
		Status:        "POSTED",
		PostedAt:      time.Now().UTC(),
	}
	s.transactions["gi:"+req.IdempotencyKey] = ack
	return ack, nil
}

func (s *ERPSimulator) PostBatchConfirmation(_ context.Context, req adapters.BatchConfirmationRequest) (adapters.ERPTransactionAck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkFaultLocked("batch_confirmation"); err != nil {
		return adapters.ERPTransactionAck{}, err
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || strings.TrimSpace(req.OrderID) == "" || strings.TrimSpace(req.BatchNumber) == "" || req.YieldMg <= 0 {
		return adapters.ERPTransactionAck{}, fmt.Errorf("%w: обязательны idempotency_key, order_id, batch_number и yield_mg > 0", adapters.ErrInvalidRequest)
	}
	if prev, exists := s.transactions["bc:"+req.IdempotencyKey]; exists {
		prev.IdempotentReplay = true
		return prev, nil
	}
	s.seq++
	ack := adapters.ERPTransactionAck{
		ERPDocumentID: fmt.Sprintf("SAP-CNF-%06d", s.seq),
		Status:        "CONFIRMED",
		PostedAt:      time.Now().UTC(),
	}
	s.transactions["bc:"+req.IdempotencyKey] = ack
	for i := range s.orders {
		if s.orders[i].OrderID == req.OrderID {
			s.orders[i].Status = "CONFIRMED"
		}
	}
	return ack, nil
}

// LIMSSimulator — автономный симулятор лабораторной информационной системы LIMS.
type LIMSSimulator struct {
	mu          sync.RWMutex
	coas        map[string]adapters.CertificateOfAnalysis
	tickets     map[string]adapters.SampleAnalysisTicket
	lotStatuses map[string]string
	faults      map[string]FaultConfig
	seq         int64
}

// NewLIMSSimulator создаёт симулятор LIMS с предзаполненными сертификатами анализа (включая OOS).
func NewLIMSSimulator(env string) (*LIMSSimulator, error) {
	if err := ValidateSimulatorAllowed(env); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	return &LIMSSimulator{
		coas: map[string]adapters.CertificateOfAnalysis{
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
		tickets:     make(map[string]adapters.SampleAnalysisTicket),
		lotStatuses: make(map[string]string),
		faults:      make(map[string]FaultConfig),
	}, nil
}

// UpsertCoA добавляет или обновляет сертификат анализа в симуляторе (для тестовых сценариев).
func (s *LIMSSimulator) UpsertCoA(coa adapters.CertificateOfAnalysis) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if coa.ApprovedAt.IsZero() {
		coa.ApprovedAt = time.Now().UTC()
	}
	s.coas[strings.TrimSpace(coa.LotNumber)] = coa
}

// InjectFault включает или отключает искусственный сбой для операции LIMS.
func (s *LIMSSimulator) InjectFault(operation string, enabled bool, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !enabled {
		delete(s.faults, operation)
		return
	}
	if strings.TrimSpace(message) == "" {
		message = "искусственный сбой симулятора LIMS"
	}
	s.faults[operation] = FaultConfig{Enabled: true, Message: message}
}

func (s *LIMSSimulator) checkFaultLocked(operation string) error {
	if f, ok := s.faults[operation]; ok && f.Enabled {
		return fmt.Errorf("%w: %s", adapters.ErrSystemUnavailable, f.Message)
	}
	return nil
}

func (s *LIMSSimulator) RequestSampleAnalysis(_ context.Context, req adapters.SampleAnalysisRequest) (adapters.SampleAnalysisTicket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkFaultLocked("request_sample"); err != nil {
		return adapters.SampleAnalysisTicket{}, err
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || strings.TrimSpace(req.SampleCode) == "" || strings.TrimSpace(req.LotNumber) == "" {
		return adapters.SampleAnalysisTicket{}, fmt.Errorf("%w: обязательны idempotency_key, sample_code и lot_number", adapters.ErrInvalidRequest)
	}
	if prev, exists := s.tickets[req.IdempotencyKey]; exists {
		prev.IdempotentReplay = true
		return prev, nil
	}
	s.seq++
	ticket := adapters.SampleAnalysisTicket{
		TicketID:     fmt.Sprintf("LIMS-SMP-%06d", s.seq),
		SampleCode:   req.SampleCode,
		LotNumber:    req.LotNumber,
		Status:       "REGISTERED",
		RegisteredAt: time.Now().UTC(),
	}
	s.tickets[req.IdempotencyKey] = ticket
	return ticket, nil
}

func (s *LIMSSimulator) FetchCoA(_ context.Context, lotNumber string) (adapters.CertificateOfAnalysis, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.checkFaultLocked("fetch_coa"); err != nil {
		return adapters.CertificateOfAnalysis{}, err
	}
	key := strings.TrimSpace(lotNumber)
	if key == "" {
		return adapters.CertificateOfAnalysis{}, fmt.Errorf("%w: номер партии обязателен", adapters.ErrInvalidRequest)
	}
	coa, ok := s.coas[key]
	if !ok {
		return adapters.CertificateOfAnalysis{}, fmt.Errorf("%w: сертификат анализа для партии %q отсутствует", adapters.ErrNotFound, key)
	}
	return coa, nil
}

func (s *LIMSSimulator) SyncLotStatus(_ context.Context, req adapters.LotStatusSyncRequest) (adapters.LotStatusSyncAck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkFaultLocked("sync_lot_status"); err != nil {
		return adapters.LotStatusSyncAck{}, err
	}
	if strings.TrimSpace(req.LotNumber) == "" || strings.TrimSpace(req.QualityStatus) == "" {
		return adapters.LotStatusSyncAck{}, fmt.Errorf("%w: обязательны lot_number и quality_status", adapters.ErrInvalidRequest)
	}
	s.lotStatuses[req.LotNumber] = req.QualityStatus
	return adapters.LotStatusSyncAck{
		LotNumber:     req.LotNumber,
		QualityStatus: req.QualityStatus,
		SyncedAt:      time.Now().UTC(),
	}, nil
}

// SerializationSimulator — автономный симулятор системы сериализации «Честный ЗНАК» / МДЛП (GS1).
type SerializationSimulator struct {
	mu         sync.RWMutex
	codes      map[string]adapters.SerializationCode
	orders     map[string]adapters.OrderCodesResult
	aggregates map[string]adapters.AggregationResult
	acks       map[string]adapters.SerializationAck
	faults     map[string]FaultConfig
	serialSeq  int64
	docSeq     int64
}

// NewSerializationSimulator создаёт симулятор системы сериализации и агрегации.
func NewSerializationSimulator(env string) (*SerializationSimulator, error) {
	if err := ValidateSimulatorAllowed(env); err != nil {
		return nil, err
	}
	return &SerializationSimulator{
		codes:      make(map[string]adapters.SerializationCode),
		orders:     make(map[string]adapters.OrderCodesResult),
		aggregates: make(map[string]adapters.AggregationResult),
		acks:       make(map[string]adapters.SerializationAck),
		faults:     make(map[string]FaultConfig),
	}, nil
}

// InjectFault включает или отключает искусственный сбой для операции сериализации.
func (s *SerializationSimulator) InjectFault(operation string, enabled bool, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !enabled {
		delete(s.faults, operation)
		return
	}
	if strings.TrimSpace(message) == "" {
		message = "искусственный сбой симулятора МДЛП"
	}
	s.faults[operation] = FaultConfig{Enabled: true, Message: message}
}

func (s *SerializationSimulator) checkFaultLocked(operation string) error {
	if f, ok := s.faults[operation]; ok && f.Enabled {
		return fmt.Errorf("%w: %s", adapters.ErrSystemUnavailable, f.Message)
	}
	return nil
}

func (s *SerializationSimulator) OrderCodes(_ context.Context, req adapters.OrderCodesRequest) (adapters.OrderCodesResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkFaultLocked("order_codes"); err != nil {
		return adapters.OrderCodesResult{}, err
	}
	gtin := strings.TrimSpace(req.GTIN)
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(gtin) != 14 || strings.TrimSpace(req.BatchNumber) == "" || req.Quantity <= 0 || req.Quantity > 10000 {
		return adapters.OrderCodesResult{}, fmt.Errorf("%w: обязательны idempotency_key, GTIN (14 цифр), batch_number и quantity в диапазоне 1..10000", adapters.ErrInvalidRequest)
	}
	if prev, exists := s.orders[req.IdempotencyKey]; exists {
		prev.IdempotentReplay = true
		return prev, nil
	}
	s.docSeq++
	now := time.Now().UTC()
	codes := make([]adapters.SerializationCode, 0, req.Quantity)
	for i := 0; i < req.Quantity; i++ {
		s.serialSeq++
		serial := fmt.Sprintf("MES%010d", s.serialSeq)
		sgtin := fmt.Sprintf("01%s21%s", gtin, serial)
		if _, dup := s.codes[sgtin]; dup {
			return adapters.OrderCodesResult{}, fmt.Errorf("%w: %s", adapters.ErrDuplicateCode, sgtin)
		}
		code := adapters.SerializationCode{
			SGTIN:        sgtin,
			GTIN:         gtin,
			SerialNumber: serial,
			BatchNumber:  req.BatchNumber,
			Status:       "ORDERED",
			IssuedAt:     now,
		}
		s.codes[sgtin] = code
		codes = append(codes, code)
	}
	res := adapters.OrderCodesResult{
		OrderID:     fmt.Sprintf("MDLP-ORD-%06d", s.docSeq),
		GTIN:        gtin,
		BatchNumber: req.BatchNumber,
		Codes:       codes,
		IssuedAt:    now,
	}
	s.orders[req.IdempotencyKey] = res
	return res, nil
}

func (s *SerializationSimulator) ReportUtilization(_ context.Context, req adapters.UtilizationReportRequest) (adapters.SerializationAck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkFaultLocked("utilization"); err != nil {
		return adapters.SerializationAck{}, err
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.SGTINs) == 0 {
		return adapters.SerializationAck{}, fmt.Errorf("%w: обязательны idempotency_key и непустой список SGTIN", adapters.ErrInvalidRequest)
	}
	if prev, exists := s.acks["util:"+req.IdempotencyKey]; exists {
		prev.IdempotentReplay = true
		return prev, nil
	}
	seen := make(map[string]struct{}, len(req.SGTINs))
	for _, sgtin := range req.SGTINs {
		if _, dup := seen[sgtin]; dup {
			return adapters.SerializationAck{}, fmt.Errorf("%w: дубликат %s в отчёте нанесения", adapters.ErrDuplicateCode, sgtin)
		}
		seen[sgtin] = struct{}{}
		rec, ok := s.codes[sgtin]
		if !ok {
			return adapters.SerializationAck{}, fmt.Errorf("%w: код %s не найден", adapters.ErrNotFound, sgtin)
		}
		if rec.Status != "ORDERED" {
			return adapters.SerializationAck{}, fmt.Errorf("%w: код %s находится в статусе %s", adapters.ErrInvalidCodeState, sgtin, rec.Status)
		}
	}
	for _, sgtin := range req.SGTINs {
		rec := s.codes[sgtin]
		rec.Status = "UTILIZED"
		s.codes[sgtin] = rec
	}
	s.docSeq++
	ack := adapters.SerializationAck{
		DocumentID:     fmt.Sprintf("MDLP-UTL-%06d", s.docSeq),
		ProcessedCount: len(req.SGTINs),
		Status:         "UTILIZED",
		ProcessedAt:    time.Now().UTC(),
	}
	s.acks["util:"+req.IdempotencyKey] = ack
	return ack, nil
}

func (s *SerializationSimulator) ReportAggregation(_ context.Context, req adapters.AggregationReportRequest) (adapters.AggregationResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkFaultLocked("aggregation"); err != nil {
		return adapters.AggregationResult{}, err
	}
	sscc := strings.TrimSpace(req.ParentSSCC)
	level := strings.ToUpper(strings.TrimSpace(req.ContainerLevel))
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(sscc) < 18 || (level != "CASE" && level != "PALLET") || len(req.ChildCodes) == 0 {
		return adapters.AggregationResult{}, fmt.Errorf("%w: обязательны idempotency_key, parent_sscc (не менее 18 символов), container_level (CASE/PALLET) и child_codes", adapters.ErrInvalidRequest)
	}
	if prev, exists := s.aggregates[req.IdempotencyKey]; exists {
		prev.IdempotentReplay = true
		return prev, nil
	}
	seen := make(map[string]struct{}, len(req.ChildCodes))
	for _, code := range req.ChildCodes {
		if _, dup := seen[code]; dup {
			return adapters.AggregationResult{}, fmt.Errorf("%w: дубликат кода %s в запросе агрегации", adapters.ErrDuplicateCode, code)
		}
		seen[code] = struct{}{}
		rec, ok := s.codes[code]
		if !ok {
			return adapters.AggregationResult{}, fmt.Errorf("%w: код %s не зарегистрирован", adapters.ErrNotFound, code)
		}
		if rec.Status == "DROPPED_OUT" {
			return adapters.AggregationResult{}, fmt.Errorf("%w: отбракованный код %s запрещено агрегировать", adapters.ErrInvalidCodeState, code)
		}
		if rec.Status == "AGGREGATED" {
			return adapters.AggregationResult{}, fmt.Errorf("%w: код %s уже агрегирован в %s", adapters.ErrDuplicateCode, code, rec.ParentSSCC)
		}
	}
	for _, code := range req.ChildCodes {
		rec := s.codes[code]
		rec.Status = "AGGREGATED"
		rec.ParentSSCC = sscc
		rec.ContainerLevel = level
		s.codes[code] = rec
	}
	s.docSeq++
	res := adapters.AggregationResult{
		DocumentID:      fmt.Sprintf("MDLP-AGG-%06d", s.docSeq),
		ParentSSCC:      sscc,
		ContainerLevel:  level,
		AggregatedCount: len(req.ChildCodes),
		ProcessedAt:     time.Now().UTC(),
	}
	s.aggregates[req.IdempotencyKey] = res
	return res, nil
}

func (s *SerializationSimulator) ReportDropout(_ context.Context, req adapters.DropoutReportRequest) (adapters.SerializationAck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkFaultLocked("dropout"); err != nil {
		return adapters.SerializationAck{}, err
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.SGTINs) == 0 || strings.TrimSpace(req.Reason) == "" {
		return adapters.SerializationAck{}, fmt.Errorf("%w: обязательны idempotency_key, sgtins и reason", adapters.ErrInvalidRequest)
	}
	if prev, exists := s.acks["drop:"+req.IdempotencyKey]; exists {
		prev.IdempotentReplay = true
		return prev, nil
	}
	for _, sgtin := range req.SGTINs {
		rec, ok := s.codes[sgtin]
		if !ok {
			return adapters.SerializationAck{}, fmt.Errorf("%w: код %s не найден", adapters.ErrNotFound, sgtin)
		}
		if rec.Status == "DROPPED_OUT" {
			return adapters.SerializationAck{}, fmt.Errorf("%w: код %s уже отбракован", adapters.ErrInvalidCodeState, sgtin)
		}
	}
	for _, sgtin := range req.SGTINs {
		rec := s.codes[sgtin]
		rec.Status = "DROPPED_OUT"
		rec.DropoutReason = req.Reason
		s.codes[sgtin] = rec
	}
	s.docSeq++
	ack := adapters.SerializationAck{
		DocumentID:     fmt.Sprintf("MDLP-DRP-%06d", s.docSeq),
		ProcessedCount: len(req.SGTINs),
		Status:         "DROPPED_OUT",
		ProcessedAt:    time.Now().UTC(),
	}
	s.acks["drop:"+req.IdempotencyKey] = ack
	return ack, nil
}

// Suite объединяет три автономных симулятора и предоставляет HTTP-обработчик для проверки HTTP-адаптеров.
type Suite struct {
	ERP           *ERPSimulator
	LIMS          *LIMSSimulator
	Serialization *SerializationSimulator
}

// NewSuite создаёт комплект симуляторов ERP, LIMS и МДЛП с проверкой запрета в PROD.
func NewSuite(env string) (*Suite, error) {
	erp, err := NewERPSimulator(env)
	if err != nil {
		return nil, err
	}
	lims, err := NewLIMSSimulator(env)
	if err != nil {
		return nil, err
	}
	ser, err := NewSerializationSimulator(env)
	if err != nil {
		return nil, err
	}
	return &Suite{ERP: erp, LIMS: lims, Serialization: ser}, nil
}

// Handler возвращает HTTP-маршрутизатор симуляторов, совместимый с HTTPErpAdapter, HTTPLimsAdapter и HTTPSerializationAdapter.
func (s *Suite) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /erp/orders", func(w http.ResponseWriter, r *http.Request) {
		orders, err := s.ERP.FetchProductionOrders(r.Context())
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusOK, map[string]any{"items": orders})
	})
	mux.HandleFunc("POST /erp/material-receipt", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.MaterialReceiptRequest
		if err := decodeSimJSON(w, r, &req); err != nil {
			writeSimError(w, err)
			return
		}
		ack, err := s.ERP.SyncMaterialReceipt(r.Context(), req)
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusOK, ack)
	})
	mux.HandleFunc("POST /erp/goods-issue", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.GoodsIssueRequest
		if err := decodeSimJSON(w, r, &req); err != nil {
			writeSimError(w, err)
			return
		}
		ack, err := s.ERP.PostGoodsIssue(r.Context(), req)
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusOK, ack)
	})
	mux.HandleFunc("POST /erp/batch-confirmation", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.BatchConfirmationRequest
		if err := decodeSimJSON(w, r, &req); err != nil {
			writeSimError(w, err)
			return
		}
		ack, err := s.ERP.PostBatchConfirmation(r.Context(), req)
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusOK, ack)
	})
	mux.HandleFunc("POST /lims/samples", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.SampleAnalysisRequest
		if err := decodeSimJSON(w, r, &req); err != nil {
			writeSimError(w, err)
			return
		}
		ticket, err := s.LIMS.RequestSampleAnalysis(r.Context(), req)
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusCreated, ticket)
	})
	mux.HandleFunc("GET /lims/coa", func(w http.ResponseWriter, r *http.Request) {
		coa, err := s.LIMS.FetchCoA(r.Context(), r.URL.Query().Get("lot_number"))
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusOK, coa)
	})
	mux.HandleFunc("POST /lims/lot-status", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.LotStatusSyncRequest
		if err := decodeSimJSON(w, r, &req); err != nil {
			writeSimError(w, err)
			return
		}
		ack, err := s.LIMS.SyncLotStatus(r.Context(), req)
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusOK, ack)
	})
	mux.HandleFunc("POST /serialization/order", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.OrderCodesRequest
		if err := decodeSimJSON(w, r, &req); err != nil {
			writeSimError(w, err)
			return
		}
		res, err := s.Serialization.OrderCodes(r.Context(), req)
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusCreated, res)
	})
	mux.HandleFunc("POST /serialization/utilization", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.UtilizationReportRequest
		if err := decodeSimJSON(w, r, &req); err != nil {
			writeSimError(w, err)
			return
		}
		ack, err := s.Serialization.ReportUtilization(r.Context(), req)
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusOK, ack)
	})
	mux.HandleFunc("POST /serialization/aggregate", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.AggregationReportRequest
		if err := decodeSimJSON(w, r, &req); err != nil {
			writeSimError(w, err)
			return
		}
		res, err := s.Serialization.ReportAggregation(r.Context(), req)
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("POST /serialization/dropout", func(w http.ResponseWriter, r *http.Request) {
		var req adapters.DropoutReportRequest
		if err := decodeSimJSON(w, r, &req); err != nil {
			writeSimError(w, err)
			return
		}
		ack, err := s.Serialization.ReportDropout(r.Context(), req)
		if err != nil {
			writeSimError(w, err)
			return
		}
		writeSimJSON(w, http.StatusOK, ack)
	})
	return mux
}

func decodeSimJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxSimBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %w", adapters.ErrInvalidRequest, err)
	}
	return nil
}

func writeSimJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeSimError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, adapters.ErrNotFound):
		writeSimJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND", "message": err.Error()})
	case errors.Is(err, adapters.ErrDuplicateCode):
		writeSimJSON(w, http.StatusConflict, map[string]string{"code": "DUPLICATE_CODE", "message": err.Error()})
	case errors.Is(err, adapters.ErrInvalidCodeState):
		writeSimJSON(w, http.StatusConflict, map[string]string{"code": "INVALID_CODE_STATE", "message": err.Error()})
	case errors.Is(err, adapters.ErrInvalidRequest):
		writeSimJSON(w, http.StatusBadRequest, map[string]string{"code": "BAD_REQUEST", "message": err.Error()})
	default:
		writeSimJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "SYSTEM_UNAVAILABLE", "message": err.Error()})
	}
}
