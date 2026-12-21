// Пакет printersim реализует виртуальный принтер этикеток ZPL/TSPL.
// Каждое задание сохраняется на диск вместе с метаданными (время, язык, размер).
package printersim

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Simulator — виртуальный принтер.
type Simulator struct {
	addr    string
	jobsDir string
	log     *slog.Logger
}

// JobMeta — метаданные сохранённого задания печати.
type JobMeta struct {
	JobID      string    `json:"job_id"`
	ReceivedAt time.Time `json:"received_at"`
	Remote     string    `json:"remote"`
	Language   string    `json:"language"`
	Bytes      int       `json:"bytes"`
	DataFile   string    `json:"data_file"`
}

// New создаёт виртуальный принтер.
func New(addr, jobsDir string, log *slog.Logger) *Simulator {
	return &Simulator{addr: addr, jobsDir: jobsDir, log: log}
}

// Run запускает приём заданий до отмены контекста.
func (s *Simulator) Run(ctx context.Context) error {
	if err := os.MkdirAll(s.jobsDir, 0o750); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); ln.Close() }()
	s.log.Info("виртуальный принтер запущен", "addr", s.addr, "jobs_dir", s.jobsDir)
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
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	data, err := io.ReadAll(io.LimitReader(conn, 1<<20))
	if err != nil && len(data) == 0 {
		return
	}
	lang := "UNKNOWN"
	t := strings.TrimSpace(string(data))
	switch {
	case strings.HasPrefix(t, "^XA") || strings.Contains(t, "^XA"):
		lang = "ZPL"
	case strings.Contains(t, "PRINT") && (strings.Contains(t, "SIZE") || strings.Contains(t, "TEXT")):
		lang = "TSPL"
	}
	id := fmt.Sprintf("%d", time.Now().UnixNano())
	dataFile := filepath.Join(s.jobsDir, id+".lbl")
	if err := os.WriteFile(dataFile, data, 0o600); err != nil {
		s.log.Error("не удалось сохранить задание", "error", err)
		return
	}
	meta := JobMeta{JobID: id, ReceivedAt: time.Now().UTC(), Remote: conn.RemoteAddr().String(), Language: lang, Bytes: len(data), DataFile: dataFile}
	b, _ := json.MarshalIndent(meta, "", "  ")
	_ = os.WriteFile(filepath.Join(s.jobsDir, id+".meta.json"), b, 0o600)
	s.log.Info("принято задание печати", "job_id", id, "language", lang, "bytes", len(data))
}
