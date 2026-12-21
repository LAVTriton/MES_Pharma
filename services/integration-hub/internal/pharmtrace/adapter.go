// Пакет pharmtrace содержит каркас изолированного адаптера системы маркировки PharmTrace (REST over HTTPS mTLS).
package pharmtrace

import "context"

// MarkingCode — код маркировки.
type MarkingCode struct {
	Code    string
	GTIN    string
	Serial  string
	BatchID string
	Status  string
}

// Adapter — интерфейс интеграции с PharmTrace.
type Adapter interface {
	RequestCodes(ctx context.Context, batchID string, count int) ([]MarkingCode, error)
	ReportAggregation(ctx context.Context, batchID string, codes []MarkingCode) error
}
