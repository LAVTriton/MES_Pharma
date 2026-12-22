package inventory

import (
	"context"
	"strings"
)

// GetLot возвращает партию сырья по идентификатору.
func (s *Service) GetLot(_ context.Context, id string) (MaterialLot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	lot, ok := s.lots[strings.TrimSpace(id)]
	if !ok {
		return MaterialLot{}, ErrLotNotFound
	}
	return lot, nil
}

// GetHU возвращает тарное место (HU) по идентификатору.
func (s *Service) GetHU(_ context.Context, id string) (HandlingUnit, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	hu, ok := s.hus[strings.TrimSpace(id)]
	if !ok {
		return HandlingUnit{}, ErrHUNotFound
	}
	return hu, nil
}
