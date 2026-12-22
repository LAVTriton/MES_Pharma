// Пакет equipment реализует модуль управления производственным оборудованием и помещениями
// по иерархии ISA-95: статусы чистоты, таймеры CHT/DHT, Hard-Gated Line Clearance,
// контроль поверок (OOT impact window) и неизменяемый электронный журнал eLogbook.
package equipment

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
)

// Status — нормативный статус чистоты и технической годности помещения или производственного оборудования.
type Status string

const (
	StatusClean              Status = "CLEAN"
	StatusDirty              Status = "DIRTY"
	StatusInUse              Status = "IN_USE"
	StatusOutOfService       Status = "OUT_OF_SERVICE"
	StatusCalibrationExpired Status = "CALIBRATION_EXPIRED"
)

// IsValid проверяет допустимость статуса оборудования или помещения.
func (s Status) IsValid() bool {
	switch s {
	case StatusClean, StatusDirty, StatusInUse, StatusOutOfService, StatusCalibrationExpired:
		return true
	default:
		return false
	}
}

var (
	ErrInvalidInput            = errors.New("некорректные входные параметры оборудования или помещения")
	ErrRoomNotFound            = errors.New("помещение не найдено")
	ErrEquipmentNotFound       = errors.New("единица производственного оборудования не найдена")
	ErrDuplicateCode           = errors.New("объект с таким кодом уже существует")
	ErrNotReadyForBatch        = errors.New("производственное оборудование или помещение не допущено к работе над серией")
	ErrLineClearanceIncomplete = errors.New("чек-лист Line Clearance заполнен не полностью")
	ErrLineClearanceFourEyes   = errors.New("нарушение требования двойной электронной подписи («четыре глаза») при Line Clearance")
	ErrCalibrationOOTRange     = errors.New("некорректный временной интервал инцидента Calibration OOT")
)

// Room — производственное помещение или весовая кабина (уровень Area/Work Center по ISA-95).
type Room struct {
	ID              string     `json:"id"`
	SiteCode        string     `json:"site_code"`
	AreaCode        string     `json:"area_code"`
	Code            string     `json:"code"`
	Name            string     `json:"name"`
	CleanClass      string     `json:"clean_class"`
	Status          Status     `json:"status"`
	CleanHoldUntil  *time.Time `json:"clean_hold_until,omitempty"`
	DirtyHoldUntil  *time.Time `json:"dirty_hold_until,omitempty"`
	ClearedForBatch string     `json:"cleared_for_batch,omitempty"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// Equipment — единица производственного оборудования (весы, смеситель, принтер этикеток и др.).
type Equipment struct {
	ID                string     `json:"id"`
	RoomID            string     `json:"room_id"`
	Code              string     `json:"code"`
	Name              string     `json:"name"`
	Kind              string     `json:"kind"`
	Manufacturer      string     `json:"manufacturer,omitempty"`
	SerialNumber      string     `json:"serial_number,omitempty"`
	Status            Status     `json:"status"`
	CleanHoldUntil    *time.Time `json:"clean_hold_until,omitempty"`
	DirtyHoldUntil    *time.Time `json:"dirty_hold_until,omitempty"`
	LastCalibrationAt *time.Time `json:"last_calibration_at,omitempty"`
	CalibrationDueAt  *time.Time `json:"calibration_due_at,omitempty"`
	ClearedForBatch   string     `json:"cleared_for_batch,omitempty"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// ChecklistItem — пункт контрольного перечня очистки линии (Line Clearance).
type ChecklistItem struct {
	Code        string `json:"code"`
	Description string `json:"description"`
	Checked     bool   `json:"checked"`
}

// LineClearance — акт Hard-Gated Line Clearance, привязанный к серии и двойной электронной подписи.
type LineClearance struct {
	ID                   string          `json:"id"`
	BatchNumber          string          `json:"batch_number"`
	RoomID               string          `json:"room_id"`
	EquipmentID          string          `json:"equipment_id"`
	Checklist            []ChecklistItem `json:"checklist"`
	Passed               bool            `json:"passed"`
	PerformerID          string          `json:"performer_id"`
	PerformerSignatureID string          `json:"performer_signature_id"`
	VerifierID           string          `json:"verifier_id"`
	VerifierSignatureID  string          `json:"verifier_signature_id"`
	ClearedAt            time.Time       `json:"cleared_at"`
	ExpiresAt            time.Time       `json:"expires_at"`
}

// LogEntry — неизменяемая запись электронного журнала оборудования (eLogbook, append-only).
type LogEntry struct {
	Seq           int64             `json:"seq"`
	OccurredAt    time.Time         `json:"occurred_at"`
	TargetType    string            `json:"target_type"`
	TargetID      string            `json:"target_id"`
	BatchNumber   string            `json:"batch_number,omitempty"`
	EventType     string            `json:"event_type"`
	OldStatus     Status            `json:"old_status,omitempty"`
	NewStatus     Status            `json:"new_status,omitempty"`
	ActorGUID     string            `json:"actor_guid"`
	ActorLogin    string            `json:"actor_login"`
	ActorRole     string            `json:"actor_role"`
	Details       map[string]string `json:"details,omitempty"`
	AuditRecordID int64             `json:"audit_record_id"`
}

// ReadinessResult — результат проверки допуска производственного оборудования и помещения к серии (Fail-Closed).
type ReadinessResult struct {
	Ready       bool      `json:"ready"`
	EquipmentID string    `json:"equipment_id"`
	RoomID      string    `json:"room_id"`
	BatchNumber string    `json:"batch_number"`
	CheckedAt   time.Time `json:"checked_at"`
	Reasons     []string  `json:"reasons,omitempty"`
}

// OOTReport — отчёт по инциденту выхода средств измерений за пределы допуска (Calibration Out-of-Tolerance).
type OOTReport struct {
	EquipmentID            string     `json:"equipment_id"`
	DetectedAt             time.Time  `json:"detected_at"`
	LastValidCalibrationAt time.Time  `json:"last_valid_calibration_at"`
	AffectedBatches        []string   `json:"affected_batches"`
	AffectedEvents         []LogEntry `json:"affected_events"`
	AuditRecordID          int64      `json:"audit_record_id"`
}

// CreateRoomRequest — запрос на регистрацию помещения или весовой кабины.
type CreateRoomRequest struct {
	ID             string     `json:"id,omitempty"`
	SiteCode       string     `json:"site_code"`
	AreaCode       string     `json:"area_code"`
	Code           string     `json:"code"`
	Name           string     `json:"name"`
	CleanClass     string     `json:"clean_class"`
	Status         Status     `json:"status,omitempty"`
	CleanHoldUntil *time.Time `json:"clean_hold_until,omitempty"`
	DirtyHoldUntil *time.Time `json:"dirty_hold_until,omitempty"`
}

// CreateEquipmentRequest — запрос на регистрацию единицы производственного оборудования.
type CreateEquipmentRequest struct {
	ID                string     `json:"id,omitempty"`
	RoomID            string     `json:"room_id"`
	Code              string     `json:"code"`
	Name              string     `json:"name"`
	Kind              string     `json:"kind"`
	Manufacturer      string     `json:"manufacturer,omitempty"`
	SerialNumber      string     `json:"serial_number,omitempty"`
	Status            Status     `json:"status,omitempty"`
	CleanHoldUntil    *time.Time `json:"clean_hold_until,omitempty"`
	DirtyHoldUntil    *time.Time `json:"dirty_hold_until,omitempty"`
	LastCalibrationAt *time.Time `json:"last_calibration_at,omitempty"`
	CalibrationDueAt  *time.Time `json:"calibration_due_at,omitempty"`
}

// StatusChangeRequest — запрос на смену статуса чистоты/состояния и таймеров CHT/DHT или поверки.
type StatusChangeRequest struct {
	Status            Status     `json:"status"`
	BatchNumber       string     `json:"batch_number,omitempty"`
	CleanHoldUntil    *time.Time `json:"clean_hold_until,omitempty"`
	DirtyHoldUntil    *time.Time `json:"dirty_hold_until,omitempty"`
	LastCalibrationAt *time.Time `json:"last_calibration_at,omitempty"`
	CalibrationDueAt  *time.Time `json:"calibration_due_at,omitempty"`
	Reason            string     `json:"reason"`
}

// LineClearanceRequest — запрос на регистрацию акта Hard-Gated Line Clearance.
type LineClearanceRequest struct {
	BatchNumber          string          `json:"batch_number"`
	Checklist            []ChecklistItem `json:"checklist"`
	PerformerSignatureID string          `json:"performer_signature_id"`
	VerifierSignatureID  string          `json:"verifier_signature_id"`
	ValidHours           int             `json:"valid_hours,omitempty"`
}

// CalibrationOOTRequest — запрос на регистрацию инцидента Calibration Out-of-Tolerance (OOT).
type CalibrationOOTRequest struct {
	DetectedAt             *time.Time `json:"detected_at,omitempty"`
	LastValidCalibrationAt *time.Time `json:"last_valid_calibration_at,omitempty"`
	Reason                 string     `json:"reason"`
}

// Service управляет производственным оборудованием, помещениями, CHT/DHT, Line Clearance и eLogbook.
type Service struct {
	auditSvc *audit.Service
	esignSvc *esign.Service
	now      func() time.Time

	mu         sync.RWMutex
	rooms      map[string]Room
	equipment  map[string]Equipment
	clearances []LineClearance
	logbook    []LogEntry
	store      Store
}

// NewService создаёт сервис управления производственным оборудованием и помещениями.
func NewService(auditSvc *audit.Service, esignSvc *esign.Service) (*Service, error) {
	if auditSvc == nil {
		return nil, errors.New("для сервиса оборудования требуется audit.Service")
	}
	if esignSvc == nil {
		return nil, errors.New("для сервиса оборудования требуется esign.Service")
	}
	return &Service{
		auditSvc:   auditSvc,
		esignSvc:   esignSvc,
		now:        func() time.Time { return time.Now().UTC() },
		rooms:      make(map[string]Room),
		equipment:  make(map[string]Equipment),
		clearances: make([]LineClearance, 0, 16),
		logbook:    make([]LogEntry, 0, 64),
	}, nil
}

// SetClock подменяет источник времени для детерминированных тестов CHT/DHT/OOT.
func (s *Service) SetClock(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn != nil {
		s.now = fn
	}
}

// CreateRoom регистрирует новое помещение или весовую кабину.
func (s *Service) CreateRoom(ctx context.Context, principal auth.Principal, req CreateRoomRequest) (Room, error) {
	code := strings.TrimSpace(req.Code)
	name := strings.TrimSpace(req.Name)
	site := strings.TrimSpace(req.SiteCode)
	area := strings.TrimSpace(req.AreaCode)
	cleanClass := strings.TrimSpace(req.CleanClass)
	if code == "" || name == "" || site == "" || area == "" || cleanClass == "" {
		return Room{}, fmt.Errorf("%w: обязательны site_code, area_code, code, name и clean_class", ErrInvalidInput)
	}
	st := req.Status
	if st == "" {
		st = StatusClean
	}
	if !st.IsValid() {
		return Room{}, fmt.Errorf("%w: недопустимый статус помещения %q", ErrInvalidInput, st)
	}

	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = code
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.rooms[id]; exists {
		return Room{}, fmt.Errorf("%w: помещение %q уже существует", ErrDuplicateCode, id)
	}
	for _, existing := range s.rooms {
		if existing.Code == code {
			return Room{}, fmt.Errorf("%w: код помещения %q уже занят", ErrDuplicateCode, code)
		}
	}

	now := s.now().UTC()
	room := Room{
		ID:             id,
		SiteCode:       site,
		AreaCode:       area,
		Code:           code,
		Name:           name,
		CleanClass:     cleanClass,
		Status:         st,
		CleanHoldUntil: cloneTimePtr(req.CleanHoldUntil),
		DirtyHoldUntil: cloneTimePtr(req.DirtyHoldUntil),
		UpdatedAt:      now,
	}

	auditRec, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "room",
		EntityID:   room.ID,
		Action:     "ROOM_CREATED",
		NewValue:   room,
		Reason:     "Регистрация производственного помещения по иерархии ISA-95",
	})
	if err != nil {
		return Room{}, err
	}

	if s.store != nil {
		if err := s.store.SaveRoom(ctx, room); err != nil {
			return Room{}, fmt.Errorf("сохранение помещения: %w", err)
		}
	}
	s.rooms[room.ID] = room
	s.appendLogLocked(ctx, LogEntry{
		OccurredAt:    now,
		TargetType:    "ROOM",
		TargetID:      room.ID,
		EventType:     "ROOM_CREATED",
		NewStatus:     room.Status,
		ActorGUID:     principal.ID,
		ActorLogin:    principal.Login,
		ActorRole:     string(principal.PrimaryRole()),
		Details:       map[string]string{"code": room.Code, "clean_class": room.CleanClass},
		AuditRecordID: auditRec.Seq,
	})
	return room, nil
}

// ListRooms возвращает перечень всех помещений, отсортированный по коду.
func (s *Service) ListRooms(_ context.Context) []Room {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Room, 0, len(s.rooms))
	for _, r := range s.rooms {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Room) int { return strings.Compare(a.Code, b.Code) })
	return out
}

// CreateEquipment регистрирует новую единицу производственного оборудования в существующем помещении.
func (s *Service) CreateEquipment(ctx context.Context, principal auth.Principal, req CreateEquipmentRequest) (Equipment, error) {
	roomID := strings.TrimSpace(req.RoomID)
	code := strings.TrimSpace(req.Code)
	name := strings.TrimSpace(req.Name)
	kind := strings.TrimSpace(req.Kind)
	if roomID == "" || code == "" || name == "" || kind == "" {
		return Equipment{}, fmt.Errorf("%w: обязательны room_id, code, name и kind", ErrInvalidInput)
	}
	st := req.Status
	if st == "" {
		st = StatusClean
	}
	if !st.IsValid() {
		return Equipment{}, fmt.Errorf("%w: недопустимый статус оборудования %q", ErrInvalidInput, st)
	}

	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = code
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.rooms[roomID]; !ok {
		return Equipment{}, fmt.Errorf("%w: %q", ErrRoomNotFound, roomID)
	}
	if _, exists := s.equipment[id]; exists {
		return Equipment{}, fmt.Errorf("%w: оборудование %q уже существует", ErrDuplicateCode, id)
	}
	for _, existing := range s.equipment {
		if existing.Code == code {
			return Equipment{}, fmt.Errorf("%w: код оборудования %q уже занят", ErrDuplicateCode, code)
		}
	}

	now := s.now().UTC()
	eq := Equipment{
		ID:                id,
		RoomID:            roomID,
		Code:              code,
		Name:              name,
		Kind:              kind,
		Manufacturer:      strings.TrimSpace(req.Manufacturer),
		SerialNumber:      strings.TrimSpace(req.SerialNumber),
		Status:            st,
		CleanHoldUntil:    cloneTimePtr(req.CleanHoldUntil),
		DirtyHoldUntil:    cloneTimePtr(req.DirtyHoldUntil),
		LastCalibrationAt: cloneTimePtr(req.LastCalibrationAt),
		CalibrationDueAt:  cloneTimePtr(req.CalibrationDueAt),
		UpdatedAt:         now,
	}

	auditRec, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "equipment",
		EntityID:   eq.ID,
		Action:     "EQUIPMENT_CREATED",
		NewValue:   eq,
		Reason:     "Регистрация единицы производственного оборудования",
	})
	if err != nil {
		return Equipment{}, err
	}

	if s.store != nil {
		if err := s.store.SaveEquipment(ctx, eq); err != nil {
			return Equipment{}, fmt.Errorf("сохранение оборудования: %w", err)
		}
	}
	s.equipment[eq.ID] = eq
	s.appendLogLocked(ctx, LogEntry{
		OccurredAt:    now,
		TargetType:    "EQUIPMENT",
		TargetID:      eq.ID,
		EventType:     "EQUIPMENT_CREATED",
		NewStatus:     eq.Status,
		ActorGUID:     principal.ID,
		ActorLogin:    principal.Login,
		ActorRole:     string(principal.PrimaryRole()),
		Details:       map[string]string{"room_id": eq.RoomID, "kind": eq.Kind},
		AuditRecordID: auditRec.Seq,
	})
	return eq, nil
}

// ListEquipment возвращает список производственного оборудования, отсортированный по коду.
func (s *Service) ListEquipment(_ context.Context) []Equipment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Equipment, 0, len(s.equipment))
	for _, eq := range s.equipment {
		out = append(out, eq)
	}
	slices.SortFunc(out, func(a, b Equipment) int { return strings.Compare(a.Code, b.Code) })
	return out
}

// GetEquipment возвращает карточку единицы производственного оборудования.
func (s *Service) GetEquipment(_ context.Context, id string) (Equipment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	eq, ok := s.equipment[strings.TrimSpace(id)]
	if !ok {
		return Equipment{}, ErrEquipmentNotFound
	}
	return eq, nil
}

// ChangeStatus изменяет статус чистоты, таймеры CHT/DHT или сроки поверки единицы оборудования
// с обязательной фиксацией в неизменяемом eLogbook и журнале аудита.
func (s *Service) ChangeStatus(ctx context.Context, principal auth.Principal, equipmentID string, req StatusChangeRequest) (Equipment, error) {
	if !req.Status.IsValid() {
		return Equipment{}, fmt.Errorf("%w: недопустимый статус %q", ErrInvalidInput, req.Status)
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		return Equipment{}, fmt.Errorf("%w: обязательно указать причину смены статуса", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	eq, ok := s.equipment[strings.TrimSpace(equipmentID)]
	if !ok {
		return Equipment{}, ErrEquipmentNotFound
	}

	oldEq := eq
	now := s.now().UTC()
	eq.Status = req.Status
	if req.CleanHoldUntil != nil {
		eq.CleanHoldUntil = cloneTimePtr(req.CleanHoldUntil)
	}
	if req.DirtyHoldUntil != nil {
		eq.DirtyHoldUntil = cloneTimePtr(req.DirtyHoldUntil)
	}
	if req.LastCalibrationAt != nil {
		eq.LastCalibrationAt = cloneTimePtr(req.LastCalibrationAt)
	}
	if req.CalibrationDueAt != nil {
		eq.CalibrationDueAt = cloneTimePtr(req.CalibrationDueAt)
	}
	if eq.Status == StatusDirty || eq.Status == StatusOutOfService || eq.Status == StatusCalibrationExpired {
		eq.ClearedForBatch = ""
	}
	eq.UpdatedAt = now

	auditRec, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "equipment",
		EntityID:   eq.ID,
		Action:     "EQUIPMENT_STATUS_CHANGED",
		OldValue:   oldEq,
		NewValue:   eq,
		Reason:     reason,
	})
	if err != nil {
		return Equipment{}, err
	}

	if s.store != nil {
		if err := s.store.SaveEquipment(ctx, eq); err != nil {
			return Equipment{}, fmt.Errorf("обновление статуса оборудования: %w", err)
		}
	}
	s.equipment[eq.ID] = eq
	s.appendLogLocked(ctx, LogEntry{
		OccurredAt:    now,
		TargetType:    "EQUIPMENT",
		TargetID:      eq.ID,
		BatchNumber:   strings.TrimSpace(req.BatchNumber),
		EventType:     "STATUS_CHANGED",
		OldStatus:     oldEq.Status,
		NewStatus:     eq.Status,
		ActorGUID:     principal.ID,
		ActorLogin:    principal.Login,
		ActorRole:     string(principal.PrimaryRole()),
		Details:       map[string]string{"reason": reason},
		AuditRecordID: auditRec.Seq,
	})
	return eq, nil
}

// RecordBatchUsage фиксирует использование оборудования в конкретной серии в eLogbook и audit_trail.
func (s *Service) RecordBatchUsage(ctx context.Context, principal auth.Principal, equipmentID, batchNumber, note string) (LogEntry, error) {
	batchNumber = strings.TrimSpace(batchNumber)
	if batchNumber == "" {
		return LogEntry{}, fmt.Errorf("%w: требуется номер серии", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	eq, ok := s.equipment[strings.TrimSpace(equipmentID)]
	if !ok {
		return LogEntry{}, ErrEquipmentNotFound
	}
	now := s.now().UTC()
	auditRec, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "equipment",
		EntityID:   eq.ID,
		Action:     "EQUIPMENT_BATCH_USAGE",
		NewValue:   map[string]string{"batch_number": batchNumber, "note": note},
		Reason:     "Фиксация эксплуатации производственного оборудования в рамках серии",
	})
	if err != nil {
		return LogEntry{}, err
	}
	entry := s.appendLogLocked(ctx, LogEntry{
		OccurredAt:    now,
		TargetType:    "EQUIPMENT",
		TargetID:      eq.ID,
		BatchNumber:   batchNumber,
		EventType:     "BATCH_USAGE",
		OldStatus:     eq.Status,
		NewStatus:     eq.Status,
		ActorGUID:     principal.ID,
		ActorLogin:    principal.Login,
		ActorRole:     string(principal.PrimaryRole()),
		Details:       map[string]string{"note": strings.TrimSpace(note)},
		AuditRecordID: auditRec.Seq,
	})
	return entry, nil
}

// RecordLineClearance выполняет Hard-Gated Line Clearance:
// проверяет полноту чек-листа и двойную электронную подпись («четыре глаза») через esign.Service.
func (s *Service) RecordLineClearance(ctx context.Context, principal auth.Principal, equipmentID string, req LineClearanceRequest) (LineClearance, error) {
	batchNumber := strings.TrimSpace(req.BatchNumber)
	if batchNumber == "" {
		return LineClearance{}, fmt.Errorf("%w: требуется номер серии batch_number", ErrInvalidInput)
	}
	if len(req.Checklist) == 0 {
		return LineClearance{}, fmt.Errorf("%w: чек-лист очистки линии не может быть пустым", ErrLineClearanceIncomplete)
	}
	for _, item := range req.Checklist {
		if strings.TrimSpace(item.Code) == "" || !item.Checked {
			return LineClearance{}, fmt.Errorf("%w: пункт %q не подтверждён", ErrLineClearanceIncomplete, item.Code)
		}
	}

	perfSigID := strings.TrimSpace(req.PerformerSignatureID)
	verSigID := strings.TrimSpace(req.VerifierSignatureID)
	if perfSigID == "" || verSigID == "" {
		return LineClearance{}, fmt.Errorf("%w: требуются идентификаторы первичной и второй электронных подписей", ErrLineClearanceFourEyes)
	}

	perfSig, ok := s.esignSvc.GetByID(ctx, perfSigID)
	if !ok {
		return LineClearance{}, fmt.Errorf("%w: первичная подпись %q не найдена", ErrLineClearanceFourEyes, perfSigID)
	}
	verSig, ok := s.esignSvc.GetByID(ctx, verSigID)
	if !ok {
		return LineClearance{}, fmt.Errorf("%w: вторая подпись контролёра %q не найдена", ErrLineClearanceFourEyes, verSigID)
	}
	if verSig.ParentSignatureID != perfSig.ID {
		return LineClearance{}, fmt.Errorf("%w: вторая подпись не связана с первичной подписью исполнителя", ErrLineClearanceFourEyes)
	}
	if perfSig.SignerID == verSig.SignerID {
		return LineClearance{}, fmt.Errorf("%w: исполнитель и контролёр совпадают (%s)", ErrLineClearanceFourEyes, perfSig.SignerID)
	}
	if verSig.SignerRole != auth.RoleSupervisor && verSig.SignerRole != auth.RoleQA {
		return LineClearance{}, fmt.Errorf("%w: контролёр должен иметь роль supervisor или qa", ErrLineClearanceFourEyes)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	eq, ok := s.equipment[strings.TrimSpace(equipmentID)]
	if !ok {
		return LineClearance{}, ErrEquipmentNotFound
	}
	room, ok := s.rooms[eq.RoomID]
	if !ok {
		return LineClearance{}, ErrRoomNotFound
	}

	now := s.now().UTC()
	validHours := req.ValidHours
	if validHours <= 0 {
		validHours = 24
	}
	lcID, err := newUUIDv4()
	if err != nil {
		return LineClearance{}, err
	}

	checklistCopy := make([]ChecklistItem, len(req.Checklist))
	copy(checklistCopy, req.Checklist)

	lc := LineClearance{
		ID:                   lcID,
		BatchNumber:          batchNumber,
		RoomID:               room.ID,
		EquipmentID:          eq.ID,
		Checklist:            checklistCopy,
		Passed:               true,
		PerformerID:          perfSig.SignerID,
		PerformerSignatureID: perfSig.ID,
		VerifierID:           verSig.SignerID,
		VerifierSignatureID:  verSig.ID,
		ClearedAt:            now,
		ExpiresAt:            now.Add(time.Duration(validHours) * time.Hour),
	}

	auditRec, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "line_clearance",
		EntityID:   lc.ID,
		Action:     "LINE_CLEARANCE_PASSED",
		NewValue:   lc,
		Reason:     fmt.Sprintf("Успешный Line Clearance для серии %s на оборудовании %s", batchNumber, eq.Code),
	})
	if err != nil {
		return LineClearance{}, err
	}

	eq.ClearedForBatch = batchNumber
	eq.UpdatedAt = now
	room.ClearedForBatch = batchNumber
	room.UpdatedAt = now
	if s.store != nil {
		if err := s.store.SaveEquipment(ctx, eq); err != nil {
			return LineClearance{}, fmt.Errorf("обновление оборудования при Line Clearance: %w", err)
		}
		if err := s.store.SaveRoom(ctx, room); err != nil {
			return LineClearance{}, fmt.Errorf("обновление помещения при Line Clearance: %w", err)
		}
		if err := s.store.SaveLineClearance(ctx, lc); err != nil {
			return LineClearance{}, fmt.Errorf("сохранение Line Clearance: %w", err)
		}
	}
	s.equipment[eq.ID] = eq
	s.rooms[room.ID] = room
	s.clearances = append(s.clearances, lc)

	s.appendLogLocked(ctx, LogEntry{
		OccurredAt:  now,
		TargetType:  "EQUIPMENT",
		TargetID:    eq.ID,
		BatchNumber: batchNumber,
		EventType:   "LINE_CLEARANCE_PASSED",
		OldStatus:   eq.Status,
		NewStatus:   eq.Status,
		ActorGUID:   principal.ID,
		ActorLogin:  principal.Login,
		ActorRole:   string(principal.PrimaryRole()),
		Details: map[string]string{
			"line_clearance_id":      lc.ID,
			"performer_signature_id": lc.PerformerSignatureID,
			"verifier_signature_id":  lc.VerifierSignatureID,
		},
		AuditRecordID: auditRec.Seq,
	})
	return lc, nil
}

// ValidateReadyForBatch выполняет проверку Fail-Closed допуска оборудования и помещения к указанной серии:
// контролируются статусы чистоты, CHT, DHT, срок поверки и действующий акт Line Clearance на данную серию.
func (s *Service) ValidateReadyForBatch(_ context.Context, equipmentID, batchNumber string, at time.Time) (ReadinessResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if at.IsZero() {
		at = s.now().UTC()
	} else {
		at = at.UTC()
	}
	batchNumber = strings.TrimSpace(batchNumber)

	eq, ok := s.equipment[strings.TrimSpace(equipmentID)]
	if !ok {
		return ReadinessResult{}, ErrEquipmentNotFound
	}
	room, ok := s.rooms[eq.RoomID]
	if !ok {
		return ReadinessResult{}, ErrRoomNotFound
	}

	reasons := make([]string, 0, 6)

	if eq.Status != StatusClean && !(eq.Status == StatusInUse && eq.ClearedForBatch == batchNumber) {
		reasons = append(reasons, fmt.Sprintf("недопустимый статус оборудования %s: %s", eq.Code, eq.Status))
	}
	if room.Status != StatusClean && !(room.Status == StatusInUse && room.ClearedForBatch == batchNumber) {
		reasons = append(reasons, fmt.Sprintf("недопустимый статус помещения %s: %s", room.Code, room.Status))
	}
	if eq.CleanHoldUntil != nil && at.After(eq.CleanHoldUntil.UTC()) {
		reasons = append(reasons, fmt.Sprintf("истёк срок хранения в чистом состоянии (CHT) оборудования %s (%s)", eq.Code, eq.CleanHoldUntil.UTC().Format(time.RFC3339)))
	}
	if eq.DirtyHoldUntil != nil && at.After(eq.DirtyHoldUntil.UTC()) {
		reasons = append(reasons, fmt.Sprintf("истёк срок хранения в грязном состоянии (DHT) оборудования %s (%s)", eq.Code, eq.DirtyHoldUntil.UTC().Format(time.RFC3339)))
	}
	if room.CleanHoldUntil != nil && at.After(room.CleanHoldUntil.UTC()) {
		reasons = append(reasons, fmt.Sprintf("истёк срок CHT помещения %s (%s)", room.Code, room.CleanHoldUntil.UTC().Format(time.RFC3339)))
	}
	if room.DirtyHoldUntil != nil && at.After(room.DirtyHoldUntil.UTC()) {
		reasons = append(reasons, fmt.Sprintf("истёк срок DHT помещения %s (%s)", room.Code, room.DirtyHoldUntil.UTC().Format(time.RFC3339)))
	}
	if eq.CalibrationDueAt != nil && at.After(eq.CalibrationDueAt.UTC()) {
		reasons = append(reasons, fmt.Sprintf("просрочена поверка оборудования %s (срок действия до %s)", eq.Code, eq.CalibrationDueAt.UTC().Format(time.RFC3339)))
	}
	if batchNumber == "" {
		reasons = append(reasons, "не указан номер серии для проверки Line Clearance")
	} else {
		hasValidLC := false
		for i := len(s.clearances) - 1; i >= 0; i-- {
			lc := s.clearances[i]
			if lc.EquipmentID == eq.ID && lc.BatchNumber == batchNumber && lc.Passed && !at.After(lc.ExpiresAt.UTC()) {
				hasValidLC = true
				break
			}
		}
		if !hasValidLC || eq.ClearedForBatch != batchNumber {
			reasons = append(reasons, fmt.Sprintf("отсутствует действующий Line Clearance на серию %s", batchNumber))
		}
	}

	res := ReadinessResult{
		Ready:       len(reasons) == 0,
		EquipmentID: eq.ID,
		RoomID:      room.ID,
		BatchNumber: batchNumber,
		CheckedAt:   at,
		Reasons:     reasons,
	}
	if !res.Ready {
		return res, fmt.Errorf("%w: %s", ErrNotReadyForBatch, strings.Join(reasons, "; "))
	}
	return res, nil
}

// ReportCalibrationOOT регистрирует инцидент выхода средства измерений за пределы допуска (Calibration OOT):
// немедленно переводит оборудование в OUT_OF_SERVICE, пишет в eLogbook и audit_trail,
// и возвращает окно воздействия (impact window) — затронутые серии и события между последней валидной поверкой и выявлением OOT.
func (s *Service) ReportCalibrationOOT(ctx context.Context, principal auth.Principal, equipmentID string, detectedAt, lastValidCalAt time.Time, reason string) (OOTReport, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "Выявлен выход средства измерений за пределы допустимой погрешности (Calibration OOT)"
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	eq, ok := s.equipment[strings.TrimSpace(equipmentID)]
	if !ok {
		return OOTReport{}, ErrEquipmentNotFound
	}
	if detectedAt.IsZero() {
		detectedAt = s.now().UTC()
	} else {
		detectedAt = detectedAt.UTC()
	}
	if lastValidCalAt.IsZero() {
		if eq.LastCalibrationAt != nil {
			lastValidCalAt = eq.LastCalibrationAt.UTC()
		} else {
			lastValidCalAt = detectedAt.Add(-30 * 24 * time.Hour)
		}
	} else {
		lastValidCalAt = lastValidCalAt.UTC()
	}
	if detectedAt.Before(lastValidCalAt) {
		return OOTReport{}, fmt.Errorf("%w: дата выявления OOT (%s) раньше последней валидной поверки (%s)",
			ErrCalibrationOOTRange, detectedAt.Format(time.RFC3339), lastValidCalAt.Format(time.RFC3339))
	}

	affectedEvents := make([]LogEntry, 0, 16)
	batchSet := make(map[string]struct{})
	for _, entry := range s.logbook {
		if entry.TargetID != eq.ID {
			continue
		}
		t := entry.OccurredAt.UTC()
		if !t.Before(lastValidCalAt) && !t.After(detectedAt) {
			affectedEvents = append(affectedEvents, entry)
			if entry.BatchNumber != "" {
				batchSet[entry.BatchNumber] = struct{}{}
			}
		}
	}
	affectedBatches := make([]string, 0, len(batchSet))
	for b := range batchSet {
		affectedBatches = append(affectedBatches, b)
	}
	slices.Sort(affectedBatches)

	oldEq := eq
	now := s.now().UTC()
	eq.Status = StatusOutOfService
	eq.ClearedForBatch = ""
	eq.UpdatedAt = now
	if s.store != nil {
		if err := s.store.SaveEquipment(ctx, eq); err != nil {
			return OOTReport{}, fmt.Errorf("сохранение оборудования OOT: %w", err)
		}
	}
	s.equipment[eq.ID] = eq

	auditRec, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "equipment",
		EntityID:   eq.ID,
		Action:     "CALIBRATION_OOT_REPORTED",
		OldValue:   oldEq,
		NewValue: map[string]any{
			"status":                    eq.Status,
			"detected_at":               detectedAt,
			"last_valid_calibration_at": lastValidCalAt,
			"affected_batches":          affectedBatches,
		},
		Reason: reason,
	})
	if err != nil {
		return OOTReport{}, err
	}

	s.appendLogLocked(ctx, LogEntry{
		OccurredAt: now,
		TargetType: "EQUIPMENT",
		TargetID:   eq.ID,
		EventType:  "CALIBRATION_OOT",
		OldStatus:  oldEq.Status,
		NewStatus:  eq.Status,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		Details: map[string]string{
			"reason":           reason,
			"affected_batches": strings.Join(affectedBatches, ","),
		},
		AuditRecordID: auditRec.Seq,
	})

	return OOTReport{
		EquipmentID:            eq.ID,
		DetectedAt:             detectedAt,
		LastValidCalibrationAt: lastValidCalAt,
		AffectedBatches:        affectedBatches,
		AffectedEvents:         affectedEvents,
		AuditRecordID:          auditRec.Seq,
	}, nil
}

// ListLogbook возвращает записи электронного журнала eLogbook для указанного объекта (или все, если targetID пуст).
func (s *Service) ListLogbook(_ context.Context, targetID string) []LogEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	targetID = strings.TrimSpace(targetID)
	out := make([]LogEntry, 0, len(s.logbook))
	for _, e := range s.logbook {
		if targetID != "" && e.TargetID != targetID {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (s *Service) appendLogLocked(ctx context.Context, entry LogEntry) LogEntry {
	if s.store != nil {
		if seq, err := s.store.AppendLogEntry(ctx, entry); err == nil && seq > 0 {
			entry.Seq = seq
		}
	}
	if entry.Seq == 0 {
		entry.Seq = int64(len(s.logbook)) + 1
	}
	s.logbook = append(s.logbook, entry)
	return entry
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.UTC()
	return &v
}

func newUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
