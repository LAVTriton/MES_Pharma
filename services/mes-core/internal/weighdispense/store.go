package weighdispense

import "context"

// Store описывает контракт постоянного хранения записей взвешивания и дозирования.
type Store interface {
	AppendDispenseRecord(ctx context.Context, rec DispenseRecord) error
}

// SetStore подключает внешнее хранилище записей взвешивания.
func (s *Service) SetStore(st Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.store = st
}

// Hydrate восстанавливает записи взвешивания при запуске сервиса.
func (s *Service) Hydrate(records []DispenseRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append([]DispenseRecord(nil), records...)
}
