// Пакет scalesim реализует TCP-эмулятор весов Sartorius SBI и Radwag ASCII.
package scalesim

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"math"
	"net"
	"strings"
	"sync"
)

// Vendor — протокол эмулируемых весов.
type Vendor string

const (
	Sartorius Vendor = "sartorius"
	Radwag    Vendor = "radwag"
)

// Simulator — эмулятор весов.
type Simulator struct {
	addr   string
	vendor Vendor
	log    *slog.Logger

	mu     sync.Mutex
	gross  float64
	tare   float64
	stable bool
}

// New создаёт эмулятор весов.
func New(addr string, v Vendor, log *slog.Logger) *Simulator {
	if v != Radwag {
		v = Sartorius
	}
	return &Simulator{addr: addr, vendor: v, log: log, gross: 125.00, stable: true}
}

// Run запускает TCP-сервер эмулятора до отмены контекста.
func (s *Simulator) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); ln.Close() }()
	s.log.Info("эмулятор весов запущен", "addr", s.addr, "vendor", s.vendor)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go s.handle(conn)
	}
}

func (s *Simulator) handle(conn net.Conn) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		cmd := strings.ToUpper(strings.TrimSpace(sc.Text()))
		resp := s.exec(cmd)
		if _, err := conn.Write([]byte(resp)); err != nil {
			return
		}
	}
}

func (s *Simulator) exec(cmd string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch cmd {
	case "T", "ESCT", "SIM:SET_TARE":
		s.tare = s.gross
		return ""
	case "Z":
		s.gross, s.tare = 0, 0
		return ""
	case "SIM:UNSTABLE":
		s.stable = false
		return ""
	case "SIM:STABLE":
		s.stable = true
		return ""
	case "P", "SI", "S", "ESCP":
		return s.frame()
	}
	if strings.HasPrefix(cmd, "SIM:LOAD ") {
		var v float64
		if _, err := fmt.Sscanf(cmd, "SIM:LOAD %f", &v); err == nil {
			s.gross = s.tare + v
		}
		return ""
	}
	return "ES\r\n"
}

func (s *Simulator) frame() string {
	net := math.Round((s.gross-s.tare)*1000) / 1000
	flag := " "
	if !s.stable {
		flag = "?"
	}
	if s.vendor == Radwag {
		st := "S"
		if !s.stable {
			st = "U"
		}
		return fmt.Sprintf("SI %s      %9.2f g   \r\n", st, net)
	}
	return fmt.Sprintf("%s     %+10.2f g\r\n", flag, net)
}
