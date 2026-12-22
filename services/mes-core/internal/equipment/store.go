package equipment

import "context"

// Store описывает контракт постоянного хранения помещений, оборудования, Line Clearance и eLogbook.
type Store interface {
	SaveRoom(ctx context.Context, room Room) error
	SaveEquipment(ctx context.Context, eq Equipment) error
	SaveLineClearance(ctx context.Context, lc LineClearance) error
	AppendLogEntry(ctx context.Context, entry LogEntry) (int64, error)
}

// SetStore подключает внешнее хранилище модуля оборудования.
func (s *Service) SetStore(st Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.store = st
}

// Hydrate восстанавливает состояние помещений, оборудования, Line Clearance и eLogbook при запуске.
func (s *Service) Hydrate(rooms []Room, eqs []Equipment, clearances []LineClearance, logbook []LogEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rooms = make(map[string]Room, len(rooms))
	for _, r := range rooms {
		s.rooms[r.ID] = r
	}
	s.equipment = make(map[string]Equipment, len(eqs))
	for _, e := range eqs {
		s.equipment[e.ID] = e
	}
	s.clearances = append([]LineClearance(nil), clearances...)
	s.logbook = append([]LogEntry(nil), logbook...)
}
