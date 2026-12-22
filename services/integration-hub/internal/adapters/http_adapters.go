package adapters

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxAdapterResponseBytes = 4 << 20 // 4 MiB

// HTTPAdapterConfig задаёт параметры подключения промышленного HTTP/JSON-адаптера.
// Учётные данные передаются исключительно через переменные окружения на этапе запуска.
type HTTPAdapterConfig struct {
	BaseURL      string
	Timeout      time.Duration
	AuthHeader   string
	AuthValue    string
	APIKeyHeader string
	APIKeyValue  string
}

type httpClientBase struct {
	baseURL      string
	client       *http.Client
	authHeader   string
	authValue    string
	apiKeyHeader string
	apiKeyValue  string
}

func newHTTPClientBase(cfg HTTPAdapterConfig) (*httpClientBase, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, ErrNotConfigured
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: недопустимый URL %q", ErrInvalidRequest, cfg.BaseURL)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
	return &httpClientBase{
		baseURL:      base,
		client:       &http.Client{Timeout: timeout, Transport: tr},
		authHeader:   strings.TrimSpace(cfg.AuthHeader),
		authValue:    strings.TrimSpace(cfg.AuthValue),
		apiKeyHeader: strings.TrimSpace(cfg.APIKeyHeader),
		apiKeyValue:  strings.TrimSpace(cfg.APIKeyValue),
	}, nil
}

func (c *httpClientBase) doJSON(ctx context.Context, method, path, idempotencyKey, correlationID string, reqBody, dst any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("%w: сериализация запроса: %w", ErrInvalidRequest, err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("%w: формирование HTTP-запроса: %w", ErrInvalidRequest, err)
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	if correlationID != "" {
		req.Header.Set("X-Correlation-ID", correlationID)
	}
	if c.authHeader != "" && c.authValue != "" {
		req.Header.Set(c.authHeader, c.authValue)
	}
	if c.apiKeyHeader != "" && c.apiKeyValue != "" {
		req.Header.Set(c.apiKeyHeader, c.apiKeyValue)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSystemUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAdapterResponseBytes))
	if err != nil {
		return fmt.Errorf("%w: чтение ответа: %w", ErrSystemUnavailable, err)
	}

	if resp.StatusCode >= 400 {
		var errPayload struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &errPayload)
		msg := errPayload.Message
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		switch resp.StatusCode {
		case http.StatusNotFound:
			return fmt.Errorf("%w: %s", ErrNotFound, msg)
		case http.StatusConflict:
			if errPayload.Code == "DUPLICATE_CODE" {
				return fmt.Errorf("%w: %s", ErrDuplicateCode, msg)
			}
			return fmt.Errorf("%w: %s", ErrInvalidCodeState, msg)
		case http.StatusBadRequest:
			return fmt.Errorf("%w: %s", ErrInvalidRequest, msg)
		default:
			return fmt.Errorf("%w: HTTP %d: %s", ErrSystemUnavailable, resp.StatusCode, msg)
		}
	}

	if dst != nil && len(data) > 0 {
		if err := json.Unmarshal(data, dst); err != nil {
			return fmt.Errorf("%w: декодирование JSON-ответа: %w", ErrSystemUnavailable, err)
		}
	}
	return nil
}

// HTTPErpAdapter — промышленный HTTP/JSON-адаптер к ERP / SAP EWM.
type HTTPErpAdapter struct {
	http *httpClientBase
}

// NewHTTPErpAdapter создаёт промышленный HTTP-адаптер ERP.
func NewHTTPErpAdapter(cfg HTTPAdapterConfig) (*HTTPErpAdapter, error) {
	base, err := newHTTPClientBase(cfg)
	if err != nil {
		return nil, err
	}
	return &HTTPErpAdapter{http: base}, nil
}

func (a *HTTPErpAdapter) FetchProductionOrders(ctx context.Context) ([]ProductionOrder, error) {
	var resp struct {
		Items []ProductionOrder `json:"items"`
	}
	if err := a.http.doJSON(ctx, http.MethodGet, "/erp/orders", "", "", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

func (a *HTTPErpAdapter) SyncMaterialReceipt(ctx context.Context, req MaterialReceiptRequest) (MaterialReceiptAck, error) {
	var ack MaterialReceiptAck
	if err := a.http.doJSON(ctx, http.MethodPost, "/erp/material-receipt", req.IdempotencyKey, req.CorrelationID, req, &ack); err != nil {
		return MaterialReceiptAck{}, err
	}
	return ack, nil
}

func (a *HTTPErpAdapter) PostGoodsIssue(ctx context.Context, req GoodsIssueRequest) (ERPTransactionAck, error) {
	var ack ERPTransactionAck
	if err := a.http.doJSON(ctx, http.MethodPost, "/erp/goods-issue", req.IdempotencyKey, req.CorrelationID, req, &ack); err != nil {
		return ERPTransactionAck{}, err
	}
	return ack, nil
}

func (a *HTTPErpAdapter) PostBatchConfirmation(ctx context.Context, req BatchConfirmationRequest) (ERPTransactionAck, error) {
	var ack ERPTransactionAck
	if err := a.http.doJSON(ctx, http.MethodPost, "/erp/batch-confirmation", req.IdempotencyKey, req.CorrelationID, req, &ack); err != nil {
		return ERPTransactionAck{}, err
	}
	return ack, nil
}

// HTTPLimsAdapter — промышленный HTTP/JSON-адаптер к LIMS.
type HTTPLimsAdapter struct {
	http *httpClientBase
}

// NewHTTPLimsAdapter создаёт промышленный HTTP-адаптер LIMS.
func NewHTTPLimsAdapter(cfg HTTPAdapterConfig) (*HTTPLimsAdapter, error) {
	base, err := newHTTPClientBase(cfg)
	if err != nil {
		return nil, err
	}
	return &HTTPLimsAdapter{http: base}, nil
}

func (a *HTTPLimsAdapter) RequestSampleAnalysis(ctx context.Context, req SampleAnalysisRequest) (SampleAnalysisTicket, error) {
	var ticket SampleAnalysisTicket
	if err := a.http.doJSON(ctx, http.MethodPost, "/lims/samples", req.IdempotencyKey, req.CorrelationID, req, &ticket); err != nil {
		return SampleAnalysisTicket{}, err
	}
	return ticket, nil
}

func (a *HTTPLimsAdapter) FetchCoA(ctx context.Context, lotNumber string) (CertificateOfAnalysis, error) {
	if strings.TrimSpace(lotNumber) == "" {
		return CertificateOfAnalysis{}, fmt.Errorf("%w: номер партии обязателен", ErrInvalidRequest)
	}
	var coa CertificateOfAnalysis
	path := "/lims/coa?lot_number=" + url.QueryEscape(strings.TrimSpace(lotNumber))
	if err := a.http.doJSON(ctx, http.MethodGet, path, "", "", nil, &coa); err != nil {
		return CertificateOfAnalysis{}, err
	}
	return coa, nil
}

func (a *HTTPLimsAdapter) SyncLotStatus(ctx context.Context, req LotStatusSyncRequest) (LotStatusSyncAck, error) {
	var ack LotStatusSyncAck
	if err := a.http.doJSON(ctx, http.MethodPost, "/lims/lot-status", req.IdempotencyKey, "", req, &ack); err != nil {
		return LotStatusSyncAck{}, err
	}
	return ack, nil
}

// HTTPSerializationAdapter — промышленный HTTP/JSON-адаптер к «Честный ЗНАК» / МДЛП.
type HTTPSerializationAdapter struct {
	http *httpClientBase
}

// NewHTTPSerializationAdapter создаёт промышленный HTTP-адаптер системы сериализации.
func NewHTTPSerializationAdapter(cfg HTTPAdapterConfig) (*HTTPSerializationAdapter, error) {
	base, err := newHTTPClientBase(cfg)
	if err != nil {
		return nil, err
	}
	return &HTTPSerializationAdapter{http: base}, nil
}

func (a *HTTPSerializationAdapter) OrderCodes(ctx context.Context, req OrderCodesRequest) (OrderCodesResult, error) {
	var res OrderCodesResult
	if err := a.http.doJSON(ctx, http.MethodPost, "/serialization/order", req.IdempotencyKey, req.CorrelationID, req, &res); err != nil {
		return OrderCodesResult{}, err
	}
	return res, nil
}

func (a *HTTPSerializationAdapter) ReportUtilization(ctx context.Context, req UtilizationReportRequest) (SerializationAck, error) {
	var ack SerializationAck
	if err := a.http.doJSON(ctx, http.MethodPost, "/serialization/utilization", req.IdempotencyKey, "", req, &ack); err != nil {
		return SerializationAck{}, err
	}
	return ack, nil
}

func (a *HTTPSerializationAdapter) ReportAggregation(ctx context.Context, req AggregationReportRequest) (AggregationResult, error) {
	var res AggregationResult
	if err := a.http.doJSON(ctx, http.MethodPost, "/serialization/aggregate", req.IdempotencyKey, req.CorrelationID, req, &res); err != nil {
		return AggregationResult{}, err
	}
	return res, nil
}

func (a *HTTPSerializationAdapter) ReportDropout(ctx context.Context, req DropoutReportRequest) (SerializationAck, error) {
	var ack SerializationAck
	if err := a.http.doJSON(ctx, http.MethodPost, "/serialization/dropout", req.IdempotencyKey, "", req, &ack); err != nil {
		return SerializationAck{}, err
	}
	return ack, nil
}

// FailClosedERPClient блокирует операции ERP при отсутствии настроенного промышленного адреса.
type FailClosedERPClient struct{}

func (FailClosedERPClient) FetchProductionOrders(context.Context) ([]ProductionOrder, error) {
	return nil, fmt.Errorf("%w: ERP / SAP EWM", ErrNotConfigured)
}
func (FailClosedERPClient) SyncMaterialReceipt(context.Context, MaterialReceiptRequest) (MaterialReceiptAck, error) {
	return MaterialReceiptAck{}, fmt.Errorf("%w: ERP / SAP EWM", ErrNotConfigured)
}
func (FailClosedERPClient) PostGoodsIssue(context.Context, GoodsIssueRequest) (ERPTransactionAck, error) {
	return ERPTransactionAck{}, fmt.Errorf("%w: ERP / SAP EWM", ErrNotConfigured)
}
func (FailClosedERPClient) PostBatchConfirmation(context.Context, BatchConfirmationRequest) (ERPTransactionAck, error) {
	return ERPTransactionAck{}, fmt.Errorf("%w: ERP / SAP EWM", ErrNotConfigured)
}

// FailClosedLIMSClient блокирует операции LIMS при отсутствии настроенного промышленного адреса.
type FailClosedLIMSClient struct{}

func (FailClosedLIMSClient) RequestSampleAnalysis(context.Context, SampleAnalysisRequest) (SampleAnalysisTicket, error) {
	return SampleAnalysisTicket{}, fmt.Errorf("%w: LIMS", ErrNotConfigured)
}
func (FailClosedLIMSClient) FetchCoA(context.Context, string) (CertificateOfAnalysis, error) {
	return CertificateOfAnalysis{}, fmt.Errorf("%w: LIMS", ErrNotConfigured)
}
func (FailClosedLIMSClient) SyncLotStatus(context.Context, LotStatusSyncRequest) (LotStatusSyncAck, error) {
	return LotStatusSyncAck{}, fmt.Errorf("%w: LIMS", ErrNotConfigured)
}

// FailClosedSerializationClient блокирует операции сериализации при отсутствии настроенного адреса.
type FailClosedSerializationClient struct{}

func (FailClosedSerializationClient) OrderCodes(context.Context, OrderCodesRequest) (OrderCodesResult, error) {
	return OrderCodesResult{}, fmt.Errorf("%w: система сериализации МДЛП", ErrNotConfigured)
}
func (FailClosedSerializationClient) ReportUtilization(context.Context, UtilizationReportRequest) (SerializationAck, error) {
	return SerializationAck{}, fmt.Errorf("%w: система сериализации МДЛП", ErrNotConfigured)
}
func (FailClosedSerializationClient) ReportAggregation(context.Context, AggregationReportRequest) (AggregationResult, error) {
	return AggregationResult{}, fmt.Errorf("%w: система сериализации МДЛП", ErrNotConfigured)
}
func (FailClosedSerializationClient) ReportDropout(context.Context, DropoutReportRequest) (SerializationAck, error) {
	return SerializationAck{}, fmt.Errorf("%w: система сериализации МДЛП", ErrNotConfigured)
}
