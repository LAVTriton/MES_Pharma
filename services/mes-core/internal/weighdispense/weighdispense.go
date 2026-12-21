// Пакет weighdispense — модуль взвешивания и дозирования (первая стадия eBR).
package weighdispense

import (
	"errors"
	"time"
)

// ErrOutOfTolerance — масса вне допусков рецептуры.
var ErrOutOfTolerance = errors.New("масса навески вне допусков рецептуры")

// Dispensation — результат отвеса навески.
type Dispensation struct {
	OrderID    string
	MaterialID string
	SourceHU   string
	TargetHU   string
	Net        float64
	Tare       float64
	Gross      float64
	Unit       string
	RawFrame   []byte
	ScaleID    string
	WeighedAt  time.Time
}

// CheckTolerance проверяет массу нетто на соответствие допускам.
func CheckTolerance(net, minQty, maxQty float64) error {
	if net < minQty || net > maxQty {
		return ErrOutOfTolerance
	}
	return nil
}
