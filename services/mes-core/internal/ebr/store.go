package ebr

import "context"

// Store описывает контракт постоянного хранения серий, шагов eBR, отклонений и решений о выпуске.
type Store interface {
	SaveBatchOrder(ctx context.Context, order BatchOrder) error
	AppendStepRecord(ctx context.Context, rec StepRecord) error
	SaveDeviation(ctx context.Context, dev Deviation) error
	AppendBatchRelease(ctx context.Context, rel BatchRelease) error
}

// SetStore подключает внешнее хранилище электронного маршрутного листа.
func (s *Service) SetStore(st Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.store = st
}

// Hydrate восстанавливает серии, выполненные шаги, отклонения и решения QA при запуске.
func (s *Service) Hydrate(batches []BatchOrder, steps []StepRecord, deviations []Deviation, releases []BatchRelease) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batches = make(map[string]BatchOrder, len(batches))
	s.batchByNum = make(map[string]string, len(batches))
	s.batchOrder = make([]string, 0, len(batches))
	for _, b := range batches {
		s.batches[b.ID] = b
		s.batchByNum[b.BatchNumber] = b.ID
		s.batchOrder = append(s.batchOrder, b.ID)
	}
	s.stepsByBatch = make(map[string][]StepRecord)
	for _, st := range steps {
		s.stepsByBatch[st.BatchID] = append(s.stepsByBatch[st.BatchID], st)
	}
	s.deviations = make(map[string]Deviation, len(deviations))
	s.devOrder = make([]string, 0, len(deviations))
	for _, d := range deviations {
		s.deviations[d.ID] = d
		s.devOrder = append(s.devOrder, d.ID)
	}
	s.devSeq = len(deviations)
	s.releases = make(map[string]BatchRelease, len(releases))
	for _, rel := range releases {
		s.releases[rel.BatchID] = rel
	}
}
