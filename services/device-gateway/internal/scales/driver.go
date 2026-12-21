// Пакет scales определяет унифицированный интерфейс драйверов весоизмерительного оборудования.
package scales

import (
	"context"
	"errors"
	"time"
)

// ErrUnstable — показание нестабильно и не может быть принято.
var ErrUnstable = errors.New("показание весов нестабильно")

// WeightReading — показание весов с исходной телеграммой (принцип Original, ALCOA+).
type WeightReading struct {
	ScaleID   string
	RawFrame  []byte
	Stable    bool
	Unit      string
	Gross     float64
	Tare      float64
	Net       float64
	Overload  bool
	Timestamp time.Time
}

// ScaleDriver — интерфейс драйвера весов конкретного производителя.
type ScaleDriver interface {
	Vendor() string
	Connect(ctx context.Context, address string) error
	Tare(ctx context.Context) error
	Zero(ctx context.Context) error
	ReadStable(ctx context.Context, timeout time.Duration) (WeightReading, error)
	Close() error
}
