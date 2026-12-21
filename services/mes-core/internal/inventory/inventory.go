// Пакет inventory — модуль движения сырья и статусов качества.
package inventory

import (
	"context"
	"time"
)

// QualityStatus — статус качества партии.
type QualityStatus string

const (
	Quarantine QualityStatus = "QUARANTINE"
	Released   QualityStatus = "RELEASED"
	Rejected   QualityStatus = "REJECTED"
	Expired    QualityStatus = "EXPIRED"
)

// HandlingUnit — тарное место (HU) с партией сырья.
type HandlingUnit struct {
	HUID       string
	MaterialID string
	LotID      string
	Status     QualityStatus
	Quantity   float64
	Unit       string
	ExpiryDate time.Time
	RetestDate *time.Time
}

// Repository — хранилище тарных мест.
type Repository interface {
	GetHU(ctx context.Context, huID string) (HandlingUnit, error)
}
