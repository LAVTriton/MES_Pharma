package integrations

import "context"

// Store описывает контракт постоянного хранения журнала интеграционных обменов и кодов маркировки.
type Store interface {
	AppendIntegrationEvent(ctx context.Context, ev IntegrationEvent) (int64, error)
	SaveSerializationCode(ctx context.Context, code SerializationCode) error
}

// SetStore подключает внешнее хранилище интеграционного контура.
func (s *Service) SetStore(st Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.store = st
}

// Hydrate восстанавливает журнал интеграционных событий при запуске сервиса.
func (s *Service) Hydrate(events []IntegrationEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append([]IntegrationEvent(nil), events...)
}
