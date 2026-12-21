// Пакет printers определяет интерфейс защищённой печати этикеток на тарные места.
package printers

import (
	"context"
	"crypto/tls"
	"errors"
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
	if j.Reprint && j.Reason == "" {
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
