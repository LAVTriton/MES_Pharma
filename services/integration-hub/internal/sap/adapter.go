// Пакет sap содержит каркас изолированного адаптера SAP ERP / SAP EWM (OData / REST over HTTPS mTLS).
package sap

import (
	"context"
	"time"
)

// ProcessOrder — производственный заказ, полученный из SAP ERP.
type ProcessOrder struct {
	OrderID    string
	MaterialID string
	BatchID    string
	Quantity   float64
	Unit       string
	PlannedAt  time.Time
}

// HandlingUnit — тарное место из SAP EWM.
type HandlingUnit struct {
	HUID          string
	MaterialID    string
	LotID         string
	QualityStatus string
	Quantity      float64
	Unit          string
}

// GoodsIssue — факт списания сырья для передачи в SAP.
type GoodsIssue struct {
	OrderID  string
	HUID     string
	Qty      float64
	Unit     string
	PostedAt time.Time
}

// Adapter — интерфейс интеграции с SAP ERP / EWM.
type Adapter interface {
	FetchProcessOrders(ctx context.Context) ([]ProcessOrder, error)
	FetchHandlingUnits(ctx context.Context, lotID string) ([]HandlingUnit, error)
	PostGoodsIssue(ctx context.Context, gi GoodsIssue) error
}
