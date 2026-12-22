// Пакет printers определяет интерфейс защищённой печати этикеток на тарные места.
package printers

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// Language — язык описания этикетки.
type Language string

const (
	ZPL  Language = "ZPL"
	TSPL Language = "TSPL"
)

// ErrInsecureTransport — попытка печати без TLS (порт 9100/TCP запрещён в PROD).
var ErrInsecureTransport = errors.New("печать без TLS запрещена")

// LabelJob — задание на печать этикетки.
type LabelJob struct {
	JobID      string
	TemplateID string
	Language   Language
	Payload    []byte
	Reprint    bool
	Reason     string // обязательна при повторной печати
}

// Validate проверяет корректность задания.
func (j LabelJob) Validate() error {
	if j.Reprint && strings.TrimSpace(j.Reason) == "" {
		return errors.New("для повторной печати обязательна причина")
	}
	if len(j.Payload) == 0 {
		return errors.New("пустое содержимое этикетки")
	}
	return nil
}

// LabelPrinter — интерфейс принтера этикеток (ZPL/TSPL over TLS, 9143/TCP).
type LabelPrinter interface {
	Connect(ctx context.Context, address string, cfg *tls.Config) error
	Print(ctx context.Context, job LabelJob) error
	Close() error
}

// MinTLSConfig возвращает минимально допустимую конфигурацию TLS для принтеров.
func MinTLSConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12}
}

// TCPPrinter реализует отправку заданий ZPL/TSPL на принтер этикеток по TLS (или открытому TCP исключительно в DEV/TEST).
type TCPPrinter struct {
	mu                sync.Mutex
	address           string
	tlsCfg            *tls.Config
	allowPlaintextDev bool
	conn              net.Conn
}

// NewTCPPrinter создаёт клиент принтера этикеток. В среде PROD allowPlaintextDev обязан быть false.
func NewTCPPrinter(allowPlaintextDev bool) *TCPPrinter {
	return &TCPPrinter{allowPlaintextDev: allowPlaintextDev}
}

func (p *TCPPrinter) Connect(ctx context.Context, address string, cfg *tls.Config) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if strings.TrimSpace(address) == "" {
		return errors.New("не указан адрес принтера этикеток")
	}
	if cfg == nil && !p.allowPlaintextDev {
		return ErrInsecureTransport
	}
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	var (
		conn net.Conn
		err  error
	)
	if cfg != nil {
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: cfg}
		conn, err = tlsDialer.DialContext(ctx, "tcp", address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return fmt.Errorf("ошибка подключения к принтеру %s: %w", address, err)
	}
	if p.conn != nil {
		_ = p.conn.Close()
	}
	p.address = address
	p.tlsCfg = cfg
	p.conn = conn
	return nil
}

func (p *TCPPrinter) Print(ctx context.Context, job LabelJob) error {
	if err := job.Validate(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == nil {
		return errors.New("принтер не подключён")
	}
	deadline := time.Now().Add(5 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	if err := p.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	_, err := p.conn.Write(job.Payload)
	return err
}

func (p *TCPPrinter) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == nil {
		return nil
	}
	err := p.conn.Close()
	p.conn = nil
	return err
}

var _ LabelPrinter = (*TCPPrinter)(nil)
