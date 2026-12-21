package audit

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"
	"time"
)

// AnchorSink выполняет внешнее якорение записей журнала аудита (SIEM / WORM-архив).
type AnchorSink interface {
	Anchor(ctx context.Context, rec AuditRecord) (string, error)
}

// NoopAnchorSink — заглушка внешнего якорения для локальной среды DEV и модульных тестов.
type NoopAnchorSink struct{}

// Anchor возвращает локальный идентификатор якорения.
func (NoopAnchorSink) Anchor(_ context.Context, rec AuditRecord) (string, error) {
	return fmt.Sprintf("dev-local:seq-%d", rec.Seq), nil
}

// SyslogAnchorSink отправляет сообщения RFC 5424 во внешний SIEM-коллектор по TCP/TLS.
type SyslogAnchorSink struct {
	Address   string
	Hostname  string
	AppName   string
	UseTLS    bool
	TLSConfig *tls.Config
	Timeout   time.Duration
}

// FormatRFC5424 формирует структурированное сообщение syslog RFC 5424.
func (s SyslogAnchorSink) FormatRFC5424(rec AuditRecord) string {
	host := s.Hostname
	if host == "" {
		host = "mes-core"
	}
	app := s.AppName
	if app == "" {
		app = "mes-audit"
	}
	ts := rec.OccurredAt.UTC().Format(time.RFC3339Nano)
	// PRI=134 (local0.info = 16*8 + 6).
	return fmt.Sprintf(
		"<134>1 %s %s %s - AUDIT_ANCHOR [mes@32473 seq=\"%d\" hash=\"%s\" prev=\"%s\" keyVersion=\"%s\" action=\"%s\"] Audit record anchored\n",
		ts,
		sanitizeSDToken(host),
		sanitizeSDToken(app),
		rec.Seq,
		rec.RecordHash,
		rec.PrevHash,
		sanitizeSDParam(rec.KeyVersion),
		sanitizeSDParam(rec.Action),
	)
}

// Anchor передаёт сообщение RFC 5424 во внешний SIEM-коллектор.
func (s SyslogAnchorSink) Anchor(ctx context.Context, rec AuditRecord) (string, error) {
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout}
	var (
		conn net.Conn
		err  error
	)
	if s.UseTLS {
		var tlsCfg *tls.Config
		if s.TLSConfig != nil {
			tlsCfg = s.TLSConfig.Clone()
			tlsCfg.MinVersion = tls.VersionTLS13
		} else {
			tlsCfg = &tls.Config{MinVersion: tls.VersionTLS13}
		}
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: tlsCfg}
		conn, err = tlsDialer.DialContext(ctx, "tcp", s.Address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", s.Address)
	}
	if err != nil {
		return "", fmt.Errorf("подключение к SIEM syslog %s: %w", s.Address, err)
	}
	defer func() {
		_ = conn.Close()
	}()

	if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return "", fmt.Errorf("установка таймаута записи SIEM: %w", err)
	}
	msg := s.FormatRFC5424(rec)
	if _, err := conn.Write([]byte(msg)); err != nil {
		return "", fmt.Errorf("отправка события в SIEM syslog: %w", err)
	}
	return fmt.Sprintf("syslog-rfc5424:%s:seq-%d", s.Address, rec.Seq), nil
}

func sanitizeSDToken(v string) string {
	return strings.Map(func(r rune) rune {
		if r < 33 || r > 126 {
			return '_'
		}
		return r
	}, v)
}

func sanitizeSDParam(v string) string {
	r := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "]", "\\]", "\n", " ", "\r", " ")
	return r.Replace(v)
}
