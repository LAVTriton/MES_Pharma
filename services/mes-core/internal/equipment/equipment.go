// Пакет equipment — модуль управления оборудованием и помещениями (ISA-95, статусы чистоты, CHT/DHT, Line Clearance).
package equipment

import (
	"context"
	"time"
)

// CleanStatus — статус чистоты помещения или оборудования.
type CleanStatus string

const (
	StatusClean    CleanStatus = "CLEAN"
	StatusDirty    CleanStatus = "DIRTY"
	StatusCleaning CleanStatus = "CLEANING"
)

// Unit — объект иерархии ISA-95 (помещение, весовая кабина, единица оборудования).
type Unit struct {
	ID              string
	ParentID        string
	Kind            string
	Status          CleanStatus
	CleanHoldUntil  *time.Time // CHT
	DirtyHoldUntil  *time.Time // DHT
	CalibrationDue  *time.Time
	ClearedForBatch string // Hard-Gated Line Clearance
}

// Repository — хранилище объектов оборудования и помещений.
type Repository interface {
	Get(ctx context.Context, id string) (Unit, error)
}

// Interlock проверяет допуск объекта к операции над серией.
type Interlock interface {
	CheckReady(ctx context.Context, unitID, batchID string, at time.Time) error
}
