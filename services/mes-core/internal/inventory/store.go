package inventory

import "context"

// Store описывает контракт постоянного хранения партий сырья, тарных мест HU и движений.
type Store interface {
	SaveLot(ctx context.Context, lot MaterialLot) error
	SaveHU(ctx context.Context, hu HandlingUnit) error
	AppendMovement(ctx context.Context, mv Movement) (int64, error)
}

// SetStore подключает внешнее хранилище склада и прослеживаемости.
func (s *Service) SetStore(st Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.store = st
}

// Hydrate восстанавливает партии сырья, тарные места HU и журнал движений при запуске.
func (s *Service) Hydrate(lots []MaterialLot, hus []HandlingUnit, movements []Movement) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lots = make(map[string]MaterialLot, len(lots))
	for _, l := range lots {
		s.lots[l.ID] = l
	}
	s.hus = make(map[string]HandlingUnit, len(hus))
	for _, h := range hus {
		s.hus[h.ID] = h
	}
	s.movements = append([]Movement(nil), movements...)
}
