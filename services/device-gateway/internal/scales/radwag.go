package scales

import (
	"context"
	"time"
)

// RadwagDriver — каркас драйвера весов Radwag (протокол Radwag ASCII через RS-232 over TCP).
type RadwagDriver struct{ address string }

func (d *RadwagDriver) Vendor() string { return "Radwag" }
func (d *RadwagDriver) Connect(_ context.Context, address string) error {
	d.address = address
	return nil
}
func (d *RadwagDriver) Tare(context.Context) error { return errNotImplemented }
func (d *RadwagDriver) Zero(context.Context) error { return errNotImplemented }
func (d *RadwagDriver) ReadStable(context.Context, time.Duration) (WeightReading, error) {
	return WeightReading{}, errNotImplemented
}
func (d *RadwagDriver) Close() error { return nil }

var _ ScaleDriver = (*RadwagDriver)(nil)
