package scales

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SartoriusDriver — драйвер весов Sartorius (протоколы SBI / MT-SICS через RS-232 over TCP).
type SartoriusDriver struct {
	mu      sync.Mutex
	scaleID string
	address string
	conn    net.Conn
}

// NewSartoriusDriver создаёт драйвер весов Sartorius для указанного идентификатора оборудования.
func NewSartoriusDriver(scaleID string) *SartoriusDriver {
	return &SartoriusDriver{scaleID: strings.TrimSpace(scaleID)}
}

func (d *SartoriusDriver) Vendor() string { return "Sartorius" }

func (d *SartoriusDriver) Connect(ctx context.Context, address string) error {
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

func (d *SartoriusDriver) Tare(ctx context.Context) error {
	return d.sendCommand(ctx, "T\r\n")
}

func (d *SartoriusDriver) Zero(ctx context.Context) error {
	return d.sendCommand(ctx, "Z\r\n")
}

func (d *SartoriusDriver) sendCommand(ctx context.Context, cmd string) error {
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

func (d *SartoriusDriver) ReadStable(ctx context.Context, timeout time.Duration) (WeightReading, error) {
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

func (d *SartoriusDriver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn == nil {
		return nil
	}
	err := d.conn.Close()
	d.conn = nil
	return err
}

// ParseScaleFrame разбирает исходную телеграмму весов форматов Sartorius SBI и MT-SICS / Radwag.
// Примеры:
//   - Sartorius SBI (стабильно):  "      +125.00 g\r\n"
//   - Sartorius SBI (нестабильно): "?     +125.00 g\r\n"
//   - MT-SICS / Radwag:            "SI S      125.00 g   \r\n" или "SI U      125.00 g   \r\n"
func ParseScaleFrame(scaleID string, raw []byte) (WeightReading, error) {
	text := strings.TrimRight(string(raw), "\r\n")
	if strings.TrimSpace(text) == "" {
		return WeightReading{}, errors.New("пустая телеграмма весов")
	}

	reading := WeightReading{
		ScaleID:   scaleID,
		RawFrame:  append([]byte(nil), raw...),
		Timestamp: time.Now().UTC(),
	}

	trimmed := strings.TrimSpace(text)
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return WeightReading{}, errors.New("некорректная телеграмма весов")
	}

	// Формат MT-SICS / Radwag: "SI S 125.00 g" или "S S 125.00 g" или "SI U 125.00 g"
	if (fields[0] == "SI" || fields[0] == "S") && len(fields) >= 4 {
		status := fields[1]
		switch status {
		case "S":
			reading.Stable = true
		case "U", "D":
			reading.Stable = false
		case "+", "-":
			reading.Overload = true
			return reading, errors.New("перегрузка весов")
		default:
			return reading, fmt.Errorf("неизвестный статус MT-SICS: %q", status)
		}
		val, err := strconv.ParseFloat(fields[2], 64)
		if err != nil {
			return reading, fmt.Errorf("некорректное значение массы %q: %w", fields[2], err)
		}
		reading.Net = val
		reading.Gross = val
		reading.Unit = fields[3]
		if !reading.Stable {
			return reading, ErrUnstable
		}
		return reading, nil
	}

	// Формат Sartorius SBI: "[ ?] +125.00 g"
	stable := true
	idx := 0
	if fields[0] == "?" {
		stable = false
		idx = 1
	} else if strings.HasPrefix(fields[0], "?") {
		stable = false
		fields[0] = strings.TrimPrefix(fields[0], "?")
	}
	if len(fields) < idx+2 {
		return reading, fmt.Errorf("неполная телеграмма Sartorius: %q", trimmed)
	}
	val, err := strconv.ParseFloat(fields[idx], 64)
	if err != nil {
		return reading, fmt.Errorf("некорректное значение массы %q: %w", fields[idx], err)
	}
	reading.Stable = stable
	reading.Net = val
	reading.Gross = val
	reading.Unit = fields[idx+1]
	if !reading.Stable {
		return reading, ErrUnstable
	}
	return reading, nil
}

// ToMilligrams преобразует массу из единицы измерения весов (mg, g, kg) в целые миллиграммы.
func ToMilligrams(value float64, unit string) (int64, error) {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "mg":
		return int64(math.Round(value)), nil
	case "g":
		return int64(math.Round(value * 1000.0)), nil
	case "kg":
		return int64(math.Round(value * 1000000.0)), nil
	default:
		return 0, fmt.Errorf("неподдерживаемая единица измерения массы: %q", unit)
	}
}

var _ ScaleDriver = (*SartoriusDriver)(nil)
