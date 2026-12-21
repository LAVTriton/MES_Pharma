package scales

import (
	"context"
	"errors"
	"time"
)

// SartoriusDriver — каркас драйвера весов Sartorius (протоколы SBI / SICS через RS-232 over TCP).
type SartoriusDriver struct{ address string }

var errNotImplemented = errors.New("функция драйвера будет реализована на Этапе 3")

func (d *SartoriusDriver) Vendor() string { return "Sartorius" }
func (d *SartoriusDriver) Connect(_ context.Context, address string) error {
	d.address = address
	return nil
}
func (d *SartoriusDriver) Tare(context.Context) error { return errNotImplemented }
func (d *SartoriusDriver) Zero(context.Context) error { return errNotImplemented }
func (d *SartoriusDriver) ReadStable(context.Context, time.Duration) (WeightReading, error) {
	return WeightReading{}, errNotImplemented
}
func (d *SartoriusDriver) Close() error { return nil }

var _ ScaleDriver = (*SartoriusDriver)(nil)
