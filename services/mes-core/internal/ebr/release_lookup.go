package ebr

import "context"

// GetRelease возвращает неизменяемое решение QA о выпуске или браковке серии, если оно принято.
func (s *Service) GetRelease(_ context.Context, batchID string) (BatchRelease, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rel, ok := s.releases[batchID]
	return rel, ok
}
