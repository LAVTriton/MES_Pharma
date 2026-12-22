package esign

import "context"

// GetByID возвращает запись электронной подписи по её идентификатору.
func (s *Service) GetByID(_ context.Context, id string) (SignatureRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, rec := range s.records {
		if rec.ID == id {
			return rec, true
		}
	}
	return SignatureRecord{}, false
}
