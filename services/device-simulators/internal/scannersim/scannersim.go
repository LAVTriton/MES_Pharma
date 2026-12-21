// Пакет scannersim реализует эмулятор промышленного сканера штрих-кодов:
// по запросу выдаёт валидные или заведомо ошибочные коды GS1-128 / GS1 DataMatrix.
package scannersim

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"strings"
)

const gs = "\x1d"

// SampleCodes — набор образцов кодов для тестирования.
var SampleCodes = map[string]string{
	"VALID_DM":         "]d2" + "0104607012345677" + "21ABC123" + gs + "17271231" + "10LOT-42",
	"VALID_GS128_SSCC": "]C1" + "00" + "346070123456789010",
	"BAD_CHECK_DIGIT":  "0104607012345678",
	"BAD_DATE":         "0104607012345677" + "17271345",
	"UNKNOWN_AI":       "99XYZ",
	"EMPTY":            "",
}

// Simulator — эмулятор сканера.
type Simulator struct {
	addr string
	log  *slog.Logger
}

// New создаёт эмулятор сканера.
func New(addr string, log *slog.Logger) *Simulator { return &Simulator{addr: addr, log: log} }

// Run запускает TCP-сервер эмулятора; клиент отправляет ключ образца и получает код.
func (s *Simulator) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); ln.Close() }()
	s.log.Info("эмулятор сканера запущен", "addr", s.addr)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go handle(conn)
	}
}

func handle(conn net.Conn) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		key := strings.ToUpper(strings.TrimSpace(sc.Text()))
		if key == "LIST" {
			var keys []string
			for k := range SampleCodes {
				keys = append(keys, k)
			}
			conn.Write([]byte(strings.Join(keys, ",") + "\n"))
			continue
		}
		code, ok := SampleCodes[key]
		if !ok {
			conn.Write([]byte("ERR unknown sample\n"))
			continue
		}
		conn.Write([]byte(code + "\n"))
	}
}
