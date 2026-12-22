package recipes

import "context"

// Store описывает контракт постоянного хранения мастер-рецептур MBR.
type Store interface {
	SaveRecipe(ctx context.Context, rec MasterRecipe) error
}

// SetStore подключает внешнее хранилище рецептур MBR.
func (s *Service) SetStore(st Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.store = st
}

// Hydrate восстанавливает каталог рецептур MBR при запуске сервиса.
func (s *Service) Hydrate(items []MasterRecipe) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recipes = make(map[string]MasterRecipe, len(items))
	for _, r := range items {
		s.recipes[r.ID] = r
	}
}
