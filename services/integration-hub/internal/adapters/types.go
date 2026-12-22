// Пакет adapters определяет промышленные контракты и HTTP/JSON-адаптеры
// для интеграции MES_Pharma с внешними корпоративными системами:
// ERP / SAP EWM, LIMS и системой сериализации и агрегации «Честный ЗНАК» / МДЛП (GS1).
package adapters

import (
	"context"
	"errors"
	"time"
)

// IntegrationMode задаёт режим работы интеграционного контура.
type IntegrationMode string

const (
	ModeLive      IntegrationMode = "LIVE"
	ModeSimulator IntegrationMode = "SIMULATOR"
)

// Типовые ошибки интеграционного контура.
var (
	ErrSystemUnavailable        = errors.New("внешняя система недоступна (режим Fail-Closed)")
	ErrNotConfigured            = errors.New("адрес внешней системы не задан (режим Fail-Closed)")
	ErrInvalidRequest           = errors.New("некорректные параметры интеграционного запроса")
	ErrNotFound                 = errors.New("запись не найдена во внешней системе")
	ErrDuplicateCode            = errors.New("обнаружено дублирование кода маркировки SGTIN")
	ErrInvalidCodeState         = errors.New("недопустимое состояние кода маркировки для операции")
	ErrSimulatorForbiddenInProd = errors.New("запуск симуляторов внешних систем в среде PROD программно запрещён")
)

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

// MaterialReceiptRequest — запрос синхронизации прихода сырья и тарных мест HU из ERP / SAP EWM.
type MaterialReceiptRequest struct {
	IdempotencyKey string   `json:"idempotency_key"`
	CorrelationID  string   `json:"correlation_id,omitempty"`
	DeliveryNumber string   `json:"delivery_number"`
	MaterialCode   string   `json:"material_code"`
	SupplierLot    string   `json:"supplier_lot"`
	HUCodes        []string `json:"hu_codes"`
	QuantityMg     int64    `json:"quantity_mg"`
}

// MaterialReceiptAck — подтверждение синхронизации прихода сырья.
type MaterialReceiptAck struct {
	DocumentNumber   string    `json:"document_number"`
	DeliveryNumber   string    `json:"delivery_number"`
	AcceptedHUs      int       `json:"accepted_hus"`
	IdempotentReplay bool      `json:"idempotent_replay"`
	ProcessedAt      time.Time `json:"processed_at"`
}

// GoodsIssueRequest — передача списания сырья в ERP / SAP EWM.
type GoodsIssueRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	CorrelationID  string `json:"correlation_id,omitempty"`
	OrderID        string `json:"order_id"`
	BatchNumber    string `json:"batch_number"`
	MaterialCode   string `json:"material_code"`
	HUCode         string `json:"hu_code"`
	QuantityMg     int64  `json:"quantity_mg"`
}

// BatchConfirmationRequest — передача факта выпуска готовой серии в ERP / SAP.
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

// ERPClient — контракт промышленной интеграции с ERP / SAP EWM.
type ERPClient interface {
	FetchProductionOrders(ctx context.Context) ([]ProductionOrder, error)
	SyncMaterialReceipt(ctx context.Context, req MaterialReceiptRequest) (MaterialReceiptAck, error)
	PostGoodsIssue(ctx context.Context, req GoodsIssueRequest) (ERPTransactionAck, error)
	PostBatchConfirmation(ctx context.Context, req BatchConfirmationRequest) (ERPTransactionAck, error)
}

// SampleAnalysisRequest — заявка в LIMS на проведение лабораторного анализа пробы.
type SampleAnalysisRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	CorrelationID  string `json:"correlation_id,omitempty"`
	SampleCode     string `json:"sample_code"`
	BatchNumber    string `json:"batch_number"`
	LotNumber      string `json:"lot_number"`
	MaterialCode   string `json:"material_code"`
	AnalysisType   string `json:"analysis_type"`
}

// SampleAnalysisTicket — зарегистрированная заявка на анализ пробы в LIMS.
type SampleAnalysisTicket struct {
	TicketID         string    `json:"ticket_id"`
	SampleCode       string    `json:"sample_code"`
	LotNumber        string    `json:"lot_number"`
	Status           string    `json:"status"`
	IdempotentReplay bool      `json:"idempotent_replay"`
	RegisteredAt     time.Time `json:"registered_at"`
}

// CertificateOfAnalysis — сертификат анализа (CoA) из LIMS.
type CertificateOfAnalysis struct {
	CoANumber       string    `json:"coa_number"`
	LotNumber       string    `json:"lot_number"`
	MaterialCode    string    `json:"material_code"`
	AssayPercent    float64   `json:"assay_percent"`
	MoisturePercent float64   `json:"moisture_percent"`
	Decision        string    `json:"decision"` // PASS или FAIL
	OOSReason       string    `json:"oos_reason,omitempty"`
	Analyst         string    `json:"analyst"`
	ApprovedAt      time.Time `json:"approved_at"`
}

// LotStatusSyncRequest — обмен статусом качества партии с LIMS.
type LotStatusSyncRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	LotNumber      string `json:"lot_number"`
	QualityStatus  string `json:"quality_status"`
	Reason         string `json:"reason,omitempty"`
}

// LotStatusSyncAck — подтверждение синхронизации статуса партии в LIMS.
type LotStatusSyncAck struct {
	LotNumber     string    `json:"lot_number"`
	QualityStatus string    `json:"quality_status"`
	SyncedAt      time.Time `json:"synced_at"`
}

// LIMSClient — контракт промышленной интеграции с LIMS.
type LIMSClient interface {
	RequestSampleAnalysis(ctx context.Context, req SampleAnalysisRequest) (SampleAnalysisTicket, error)
	FetchCoA(ctx context.Context, lotNumber string) (CertificateOfAnalysis, error)
	SyncLotStatus(ctx context.Context, req LotStatusSyncRequest) (LotStatusSyncAck, error)
}

// SerializationCode — единица маркировки GS1 SGTIN («Честный ЗНАК» / МДЛП).
type SerializationCode struct {
	SGTIN          string    `json:"sgtin"`
	GTIN           string    `json:"gtin"`
	SerialNumber   string    `json:"serial_number"`
	BatchNumber    string    `json:"batch_number"`
	Status         string    `json:"status"` // ORDERED, UTILIZED, AGGREGATED, DROPPED_OUT
	ParentSSCC     string    `json:"parent_sscc,omitempty"`
	ContainerLevel string    `json:"container_level,omitempty"` // CASE или PALLET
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

// OrderCodesResult — результат эмиссии кодов маркировки SGTIN.
type OrderCodesResult struct {
	OrderID          string              `json:"order_id"`
	GTIN             string              `json:"gtin"`
	BatchNumber      string              `json:"batch_number"`
	Codes            []SerializationCode `json:"codes"`
	IdempotentReplay bool                `json:"idempotent_replay"`
	IssuedAt         time.Time           `json:"issued_at"`
}

// UtilizationReportRequest — отчёт о нанесении кодов маркировки.
type UtilizationReportRequest struct {
	IdempotencyKey string   `json:"idempotency_key"`
	BatchNumber    string   `json:"batch_number"`
	SGTINs         []string `json:"sgtins"`
}

// AggregationReportRequest — отчёт об агрегации SGTIN в транспортный короб или паллету SSCC.
type AggregationReportRequest struct {
	IdempotencyKey string   `json:"idempotency_key"`
	CorrelationID  string   `json:"correlation_id,omitempty"`
	BatchNumber    string   `json:"batch_number"`
	ParentSSCC     string   `json:"parent_sscc"`
	ContainerLevel string   `json:"container_level"` // CASE или PALLET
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

// DropoutReportRequest — отчёт об отбраковке кодов маркировки.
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

// SerializationClient — контракт промышленной интеграции с «Честный ЗНАК» / МДЛП / GS1.
type SerializationClient interface {
	OrderCodes(ctx context.Context, req OrderCodesRequest) (OrderCodesResult, error)
	ReportUtilization(ctx context.Context, req UtilizationReportRequest) (SerializationAck, error)
	ReportAggregation(ctx context.Context, req AggregationReportRequest) (AggregationResult, error)
	ReportDropout(ctx context.Context, req DropoutReportRequest) (SerializationAck, error)
}
