package scales

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// RadwagDriver — драйвер весов Radwag (протокол Radwag ASCII / MT-SICS через RS-232 over TCP).
type RadwagDriver struct {
	mu      sync.Mutex
	scaleID string
	address string
	conn    net.Conn
}

// NewRadwagDriver создаёт драйвер весов Radwag для указанного идентификатора оборудования.
func NewRadwagDriver(scaleID string) *RadwagDriver {
	return &RadwagDriver{scaleID: strings.TrimSpace(scaleID)}
}

func (d *RadwagDriver) Vendor() string { return "Radwag" }

func (d *RadwagDriver) Connect(ctx context.Context, address string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if strings.TrimSpace(address) == "" {
		return errors.New("не указан TCP-адрес весов")
	}
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("ошибка подключения к весам %s: %w", address, err)
	}
	if d.conn != nil {
		_ = d.conn.Close()
	}
	d.address = address
	d.conn = conn
	return nil
}

func (d *RadwagDriver) Tare(ctx context.Context) error {
	return d.sendCommand(ctx, "T\r\n")
}

func (d *RadwagDriver) Zero(ctx context.Context) error {
	return d.sendCommand(ctx, "Z\r\n")
}

func (d *RadwagDriver) sendCommand(ctx context.Context, cmd string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn == nil {
		return errors.New("весы не подключены")
	}
	deadline := time.Now().Add(3 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	if err := d.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	_, err := d.conn.Write([]byte(cmd))
	return err
}

func (d *RadwagDriver) ReadStable(ctx context.Context, timeout time.Duration) (WeightReading, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn == nil {
		return WeightReading{}, errors.New("весы не подключены")
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	if err := d.conn.SetDeadline(deadline); err != nil {
		return WeightReading{}, err
	}
	if _, err := d.conn.Write([]byte("SI\r\n")); err != nil {
		return WeightReading{}, fmt.Errorf("ошибка отправки команды SI: %w", err)
	}
	reader := bufio.NewReader(d.conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		return WeightReading{}, fmt.Errorf("ошибка чтения телеграммы весов: %w", err)
	}
	return ParseScaleFrame(d.scaleID, []byte(line))
}

func (d *RadwagDriver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn == nil {
		return nil
	}
	err := d.conn.Close()
	d.conn = nil
	return err
}

var _ ScaleDriver = (*RadwagDriver)(nil)
