package esign

import "context"

// Store описывает контракт постоянного хранения электронных подписей (21 CFR Part 11).
type Store interface {
	SaveSignature(ctx context.Context, rec SignatureRecord) error
}

// SetStore подключает внешнее хранилище электронных подписей.
func (s *Service) SetStore(st Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.store = st
}

// Hydrate загружает ранее сохранённые электронные подписи при запуске сервиса.
func (s *Service) Hydrate(records []SignatureRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = make([]SignatureRecord, 0, len(records))
	s.byID = make(map[string]SignatureRecord, len(records))
	for _, r := range records {
		s.records = append(s.records, r)
		s.byID[r.ID] = r
	}
}
