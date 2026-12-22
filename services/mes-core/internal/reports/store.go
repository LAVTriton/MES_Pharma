package reports

import (
	"context"
	"time"
)

// GMPReportRecord описывает запись регламентного отчёта GMP для архива mes.gmp_reports.
type GMPReportRecord struct {
	ID               string
	ReportType       string
	BatchID          string
	BatchNumber      string
	PayloadJSON      []byte
	PayloadSHA256    string
	SignatureB64     string
	CryptoAlgorithm  string
	CryptoKeyVersion string
	GeneratedBy      string
	AuditRecordID    int64
	GeneratedAt      time.Time
}

// Store описывает контракт постоянного хранения регламентных отчётов GMP.
type Store interface {
	AppendGMPReport(ctx context.Context, rec GMPReportRecord) error
}

// SetStore подключает внешнее хранилище архива регламентных отчётов GMP.
func (s *Service) SetStore(st Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.store = st
}

// Hydrate восстанавливает архив сводных досье серий eBR при запуске сервиса.
func (s *Service) Hydrate(dossiers []BatchDossier) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dossiers = make(map[string]BatchDossier, len(dossiers))
	s.order = make([]string, 0, len(dossiers))
	for _, d := range dossiers {
		s.dossiers[d.ID] = d
		s.order = append(s.order, d.ID)
	}
}
