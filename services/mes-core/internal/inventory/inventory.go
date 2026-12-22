// Пакет inventory реализует модуль движения сырья, партий, тарных мест (Handling Units),
// управления статусами качества (QA), автоматического подбора по FEFO и полной прослеживаемости (Genealogy).
package inventory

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

// QualityStatus — статус качества партии сырья.
type QualityStatus string

const (
	StatusQuarantine QualityStatus = "QUARANTINE"
	StatusApproved   QualityStatus = "APPROVED"
	StatusRejected   QualityStatus = "REJECTED"
	StatusExpired    QualityStatus = "EXPIRED"
)

// IsValid проверяет допустимость статуса качества партии.
func (q QualityStatus) IsValid() bool {
	switch q {
	case StatusQuarantine, StatusApproved, StatusRejected, StatusExpired:
		return true
	default:
		return false
	}
}

// MovementType — тип складской или производственной операции с тарным местом.
type MovementType string

const (
	MoveReceipt         MovementType = "RECEIPT"
	MoveIssueToBatch    MovementType = "ISSUE_TO_BATCH"
	MoveReturnFromBatch MovementType = "RETURN_FROM_BATCH"
	MoveScrap           MovementType = "SCRAP"
)

// IsValid проверяет допустимость типа движения.
func (m MovementType) IsValid() bool {
	switch m {
	case MoveReceipt, MoveIssueToBatch, MoveReturnFromBatch, MoveScrap:
		return true
	default:
		return false
	}
}

var (
	ErrInvalidInput         = errors.New("некорректные параметры партии или тарного места")
	ErrLotNotFound          = errors.New("партия сырья не найдена")
	ErrHUNotFound           = errors.New("тарное место (HU) не найдено")
	ErrDuplicateCode        = errors.New("партия или тарное место с таким кодом уже существует")
	ErrQARoleRequired       = errors.New("изменение статуса качества партии разрешено исключительно роли QA")
	ErrRejectedLotImmutable = errors.New("перевод забракованной партии (REJECTED) обратно в APPROVED запрещён")
	ErrLotNotApproved       = errors.New("отпуск сырья запрещён: партия не имеет статуса APPROVED или срок годности истёк")
	ErrInsufficientStock    = errors.New("недостаточный остаток одобренного сырья с действующим сроком годности")
)

// CoA — данные сертификата анализа (Certificate of Analysis) партии сырья.
type CoA struct {
	Number          string  `json:"number"`
	AssayPercent    float64 `json:"assay_percent"`
	MoisturePercent float64 `json:"moisture_percent"`
	PotencyBasis    string  `json:"potency_basis"` // AS_IS, ANHYDROUS, DRIED
}

// MaterialLot — партия сырья или вспомогательного материала.
type MaterialLot struct {
	ID                string        `json:"id"`
	MaterialCode      string        `json:"material_code"`
	MaterialName      string        `json:"material_name"`
	SupplierLot       string        `json:"supplier_lot"`
	InternalLot       string        `json:"internal_lot"`
	QualityStatus     QualityStatus `json:"quality_status"`
	CoA               CoA           `json:"coa"`
	ManufacturedAt    time.Time     `json:"manufactured_at"`
	ExpiryDate        time.Time     `json:"expiry_date"`
	RetestDate        *time.Time    `json:"retest_date,omitempty"`
	StatusChangedBy   string        `json:"status_changed_by,omitempty"`
	StatusSignatureID string        `json:"status_signature_id,omitempty"`
	CreatedAt         time.Time     `json:"created_at"`
	UpdatedAt         time.Time     `json:"updated_at"`
}

// HandlingUnit — тарное место (HU), совместимое с SAP EWM HU и GS1 (SSCC/GTIN).
type HandlingUnit struct {
	ID                string    `json:"id"`
	HUCode            string    `json:"hu_code"`
	SSCC              string    `json:"sscc,omitempty"`
	GTIN              string    `json:"gtin,omitempty"`
	LotID             string    `json:"lot_id"`
	MaterialCode      string    `json:"material_code"`
	QuantityMg        int64     `json:"quantity_mg"`
	InitialQuantityMg int64     `json:"initial_quantity_mg"`
	StorageZone       string    `json:"storage_zone"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// Movement — неизменяемая запись движения сырья (append-only) для прослеживаемости (Genealogy).
type Movement struct {
	Seq            int64        `json:"seq"`
	OccurredAt     time.Time    `json:"occurred_at"`
	Type           MovementType `json:"type"`
	HUID           string       `json:"hu_id"`
	HUCode         string       `json:"hu_code"`
	LotID          string       `json:"lot_id"`
	InternalLot    string       `json:"internal_lot"`
	MaterialCode   string       `json:"material_code"`
	BatchNumber    string       `json:"batch_number,omitempty"`
	QuantityMg     int64        `json:"quantity_mg"`
	BalanceAfterMg int64        `json:"balance_after_mg"`
	ActorGUID      string       `json:"actor_guid"`
	ActorLogin     string       `json:"actor_login"`
	Reason         string       `json:"reason"`
	AuditRecordID  int64        `json:"audit_record_id"`
}

// CreateLotRequest — запрос на регистрацию новой партии сырья (исходный статус QUARANTINE).
type CreateLotRequest struct {
	MaterialCode   string     `json:"material_code"`
	MaterialName   string     `json:"material_name"`
	SupplierLot    string     `json:"supplier_lot"`
	InternalLot    string     `json:"internal_lot"`
	CoA            CoA        `json:"coa"`
	ManufacturedAt time.Time  `json:"manufactured_at"`
	ExpiryDate     time.Time  `json:"expiry_date"`
	RetestDate     *time.Time `json:"retest_date,omitempty"`
}

// ChangeQualityStatusRequest — запрос QA на перевод статуса качества партии с электронной подписью.
type ChangeQualityStatusRequest struct {
	Status          QualityStatus `json:"status"`
	Reason          string        `json:"reason"`
	ReAuthConfirmed bool          `json:"reauth_confirmed"`
	ReAuthProof     string        `json:"reauth_proof,omitempty"`
}

// CreateHURequest — запрос на регистрацию тарного места (Handling Unit) по партии.
type CreateHURequest struct {
	HUCode      string `json:"hu_code"`
	SSCC        string `json:"sscc,omitempty"`
	GTIN        string `json:"gtin,omitempty"`
	LotID       string `json:"lot_id"`
	QuantityMg  int64  `json:"quantity_mg"`
	StorageZone string `json:"storage_zone"`
}

// FEFORequest — запрос автоматического подбора тарных мест по алгоритму FEFO.
type FEFORequest struct {
	MaterialCode string     `json:"material_code"`
	RequiredMg   int64      `json:"required_mg"`
	AsOf         *time.Time `json:"as_of,omitempty"`
}

// AllocationItem — единица подбора FEFO по конкретному тарному месту.
type AllocationItem struct {
	HUID        string    `json:"hu_id"`
	HUCode      string    `json:"hu_code"`
	LotID       string    `json:"lot_id"`
	InternalLot string    `json:"internal_lot"`
	ExpiryDate  time.Time `json:"expiry_date"`
	AllocatedMg int64     `json:"allocated_mg"`
	AvailableMg int64     `json:"available_mg"`
}

// FEFOResult — итоговый план отбора тарных мест по FEFO.
type FEFOResult struct {
	MaterialCode string           `json:"material_code"`
	RequestedMg  int64            `json:"requested_mg"`
	AllocatedMg  int64            `json:"allocated_mg"`
	Items        []AllocationItem `json:"items"`
}

// MovementRequest — запрос на регистрацию операции движения сырья.
type MovementRequest struct {
	Type        MovementType `json:"type"`
	HUID        string       `json:"hu_id"`
	BatchNumber string       `json:"batch_number,omitempty"`
	QuantityMg  int64        `json:"quantity_mg"`
	Reason      string       `json:"reason"`
}

// GenealogyReport — отчёт прослеживаемости (прямой: партия/HU -> серии; обратной: серия -> партии/HU).
type GenealogyReport struct {
	QueryType      string     `json:"query_type"`
	QueryID        string     `json:"query_id"`
	RelatedBatches []string   `json:"related_batches"`
	RelatedLots    []string   `json:"related_lots"`
	RelatedHUs     []string   `json:"related_hus"`
	Movements      []Movement `json:"movements"`
}

// Service управляет партиями сырья, тарными местами, статусами качества, FEFO и прослеживаемостью.
type Service struct {
	auditSvc *audit.Service
	esignSvc *esign.Service
	now      func() time.Time

	mu        sync.RWMutex
	lots      map[string]MaterialLot
	hus       map[string]HandlingUnit
	movements []Movement
	store     Store
}

// NewService создаёт сервис управления движением сырья и статусами качества.
func NewService(auditSvc *audit.Service, esignSvc *esign.Service) (*Service, error) {
	if auditSvc == nil {
		return nil, errors.New("для сервиса сырья требуется audit.Service")
	}
	if esignSvc == nil {
		return nil, errors.New("для сервиса сырья требуется esign.Service")
	}
	return &Service{
		auditSvc:  auditSvc,
		esignSvc:  esignSvc,
		now:       func() time.Time { return time.Now().UTC() },
		lots:      make(map[string]MaterialLot),
		hus:       make(map[string]HandlingUnit),
		movements: make([]Movement, 0, 64),
	}, nil
}

// SetClock подменяет источник времени для детерминированных тестов FEFO и сроков годности.
func (s *Service) SetClock(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn != nil {
		s.now = fn
	}
}

// CreateLot регистрирует новую партию сырья в статусе QUARANTINE.
func (s *Service) CreateLot(ctx context.Context, principal auth.Principal, req CreateLotRequest) (MaterialLot, error) {
	matCode := strings.TrimSpace(req.MaterialCode)
	matName := strings.TrimSpace(req.MaterialName)
	supLot := strings.TrimSpace(req.SupplierLot)
	intLot := strings.TrimSpace(req.InternalLot)
	if matCode == "" || matName == "" || supLot == "" || intLot == "" {
		return MaterialLot{}, fmt.Errorf("%w: обязательны material_code, material_name, supplier_lot и internal_lot", ErrInvalidInput)
	}
	if req.CoA.AssayPercent <= 0 || req.CoA.AssayPercent > 100 || req.CoA.MoisturePercent < 0 || req.CoA.MoisturePercent >= 100 {
		return MaterialLot{}, fmt.Errorf("%w: некорректные показатели CoA (assay_percent / moisture_percent)", ErrInvalidInput)
	}
	basis := strings.ToUpper(strings.TrimSpace(req.CoA.PotencyBasis))
	if basis == "" {
		basis = "AS_IS"
	}
	if basis != "AS_IS" && basis != "ANHYDROUS" && basis != "DRIED" {
		return MaterialLot{}, fmt.Errorf("%w: недопустимый potency_basis %q", ErrInvalidInput, basis)
	}
	if req.ExpiryDate.IsZero() {
		return MaterialLot{}, fmt.Errorf("%w: обязателен срок годности expiry_date", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, existing := range s.lots {
		if existing.InternalLot == intLot {
			return MaterialLot{}, fmt.Errorf("%w: внутренняя партия %q уже зарегистрирована", ErrDuplicateCode, intLot)
		}
	}

	id, err := newUUIDv4()
	if err != nil {
		return MaterialLot{}, err
	}
	now := s.now().UTC()
	mfg := req.ManufacturedAt.UTC()
	if mfg.IsZero() {
		mfg = now
	}
	var retest *time.Time
	if req.RetestDate != nil {
		v := req.RetestDate.UTC()
		retest = &v
	}

	lot := MaterialLot{
		ID:            id,
		MaterialCode:  matCode,
		MaterialName:  matName,
		SupplierLot:   supLot,
		InternalLot:   intLot,
		QualityStatus: StatusQuarantine,
		CoA: CoA{
			Number:          strings.TrimSpace(req.CoA.Number),
			AssayPercent:    req.CoA.AssayPercent,
			MoisturePercent: req.CoA.MoisturePercent,
			PotencyBasis:    basis,
		},
		ManufacturedAt: mfg,
		ExpiryDate:     req.ExpiryDate.UTC(),
		RetestDate:     retest,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	if _, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "material_lot",
		EntityID:   lot.ID,
		Action:     "MATERIAL_LOT_CREATED",
		NewValue:   lot,
		Reason:     fmt.Sprintf("Поступление партии сырья %s (%s) в статус QUARANTINE", lot.InternalLot, lot.MaterialCode),
	}); err != nil {
		return MaterialLot{}, err
	}

	if s.store != nil {
		if err := s.store.SaveLot(ctx, lot); err != nil {
			return MaterialLot{}, fmt.Errorf("сохранение партии сырья: %w", err)
		}
	}
	s.lots[lot.ID] = lot
	return lot, nil
}

// ListLots возвращает перечень партий сырья (с опциональным фильтром по коду материала).
func (s *Service) ListLots(_ context.Context, materialCode string) []MaterialLot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	materialCode = strings.TrimSpace(materialCode)
	out := make([]MaterialLot, 0, len(s.lots))
	for _, l := range s.lots {
		if materialCode != "" && l.MaterialCode != materialCode {
			continue
		}
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b MaterialLot) int {
		if a.ExpiryDate.Before(b.ExpiryDate) {
			return -1
		}
		if a.ExpiryDate.After(b.ExpiryDate) {
			return 1
		}
		return strings.Compare(a.InternalLot, b.InternalLot)
	})
	return out
}

// ChangeQualityStatus переводит статус качества партии сырья:
// допускается только ролью QA с обязательной электронной подписью 21 CFR Part 11 и записью в audit_trail;
// перевод из REJECTED обратно в APPROVED программно запрещён.
func (s *Service) ChangeQualityStatus(ctx context.Context, principal auth.Principal, lotID string, req ChangeQualityStatusRequest) (MaterialLot, error) {
	if !auth.HasAnyRole(principal.Roles, auth.RoleQA) {
		return MaterialLot{}, ErrQARoleRequired
	}
	if !req.Status.IsValid() {
		return MaterialLot{}, fmt.Errorf("%w: недопустимый статус качества %q", ErrInvalidInput, req.Status)
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		return MaterialLot{}, fmt.Errorf("%w: обязательно указать причину изменения статуса качества", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	lot, ok := s.lots[strings.TrimSpace(lotID)]
	if !ok {
		return MaterialLot{}, ErrLotNotFound
	}
	if lot.QualityStatus == StatusRejected && req.Status == StatusApproved {
		return MaterialLot{}, ErrRejectedLotImmutable
	}

	meaning := esign.MeaningApprovedBy
	if req.Status == StatusApproved {
		meaning = esign.MeaningReleasedBy
	} else if req.Status == StatusRejected || req.Status == StatusExpired {
		meaning = esign.MeaningVerifiedBy
	}

	payload := fmt.Sprintf("lot_id=%s;internal_lot=%s;from=%s;to=%s", lot.ID, lot.InternalLot, lot.QualityStatus, req.Status)
	sig, err := s.esignSvc.Sign(ctx, principal, esign.SignRequest{
		EntityType:      "material_lot",
		EntityID:        lot.ID,
		Meaning:         meaning,
		Reason:          reason,
		Payload:         payload,
		ReAuthConfirmed: req.ReAuthConfirmed,
		ReAuthProof:     req.ReAuthProof,
	})
	if err != nil {
		return MaterialLot{}, err
	}

	oldLot := lot
	now := s.now().UTC()
	lot.QualityStatus = req.Status
	lot.StatusChangedBy = principal.Login
	lot.StatusSignatureID = sig.ID
	lot.UpdatedAt = now

	if _, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "material_lot",
		EntityID:   lot.ID,
		Action:     "LOT_QUALITY_STATUS_CHANGED",
		OldValue:   oldLot,
		NewValue:   lot,
		Reason:     reason,
	}); err != nil {
		return MaterialLot{}, err
	}

	if s.store != nil {
		if err := s.store.SaveLot(ctx, lot); err != nil {
			return MaterialLot{}, fmt.Errorf("обновление статуса партии сырья: %w", err)
		}
	}
	s.lots[lot.ID] = lot
	return lot, nil
}

// CreateHU регистрирует тарное место (Handling Unit) и фиксирует операцию RECEIPT.
func (s *Service) CreateHU(ctx context.Context, principal auth.Principal, req CreateHURequest) (HandlingUnit, error) {
	huCode := strings.TrimSpace(req.HUCode)
	lotID := strings.TrimSpace(req.LotID)
	zone := strings.TrimSpace(req.StorageZone)
	if huCode == "" || lotID == "" || zone == "" || req.QuantityMg <= 0 {
		return HandlingUnit{}, fmt.Errorf("%w: обязательны hu_code, lot_id, storage_zone и quantity_mg > 0", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	lot, ok := s.lots[lotID]
	if !ok {
		return HandlingUnit{}, ErrLotNotFound
	}
	for _, existing := range s.hus {
		if existing.HUCode == huCode {
			return HandlingUnit{}, fmt.Errorf("%w: тарное место %q уже существует", ErrDuplicateCode, huCode)
		}
	}

	id, err := newUUIDv4()
	if err != nil {
		return HandlingUnit{}, err
	}
	now := s.now().UTC()
	hu := HandlingUnit{
		ID:                id,
		HUCode:            huCode,
		SSCC:              strings.TrimSpace(req.SSCC),
		GTIN:              strings.TrimSpace(req.GTIN),
		LotID:             lot.ID,
		MaterialCode:      lot.MaterialCode,
		QuantityMg:        req.QuantityMg,
		InitialQuantityMg: req.QuantityMg,
		StorageZone:       zone,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	auditRec, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "handling_unit",
		EntityID:   hu.ID,
		Action:     "HU_RECEIVED",
		NewValue:   hu,
		Reason:     fmt.Sprintf("Приёмка тарного места %s партии %s", hu.HUCode, lot.InternalLot),
	})
	if err != nil {
		return HandlingUnit{}, err
	}

	if s.store != nil {
		if err := s.store.SaveHU(ctx, hu); err != nil {
			return HandlingUnit{}, fmt.Errorf("сохранение тарного места HU: %w", err)
		}
	}
	s.hus[hu.ID] = hu
	s.appendMovementLocked(ctx, Movement{
		OccurredAt:     now,
		Type:           MoveReceipt,
		HUID:           hu.ID,
		HUCode:         hu.HUCode,
		LotID:          lot.ID,
		InternalLot:    lot.InternalLot,
		MaterialCode:   lot.MaterialCode,
		QuantityMg:     hu.QuantityMg,
		BalanceAfterMg: hu.QuantityMg,
		ActorGUID:      principal.ID,
		ActorLogin:     principal.Login,
		Reason:         "Приёмка на склад",
		AuditRecordID:  auditRec.Seq,
	})
	return hu, nil
}

// ListHUs возвращает перечень тарных мест.
func (s *Service) ListHUs(_ context.Context, materialCode string) []HandlingUnit {
	s.mu.RLock()
	defer s.mu.RUnlock()
	materialCode = strings.TrimSpace(materialCode)
	out := make([]HandlingUnit, 0, len(s.hus))
	for _, hu := range s.hus {
		if materialCode != "" && hu.MaterialCode != materialCode {
			continue
		}
		out = append(out, hu)
	}
	slices.SortFunc(out, func(a, b HandlingUnit) int { return strings.Compare(a.HUCode, b.HUCode) })
	return out
}

// AllocateFEFO подбирает тарные места по правилу FEFO (First Expired, First Out):
// допускаются исключительно партии со статусом APPROVED и неистёкшим сроком годности (Fail-Closed).
func (s *Service) AllocateFEFO(_ context.Context, materialCode string, requiredMg int64, at time.Time) (FEFOResult, error) {
	materialCode = strings.TrimSpace(materialCode)
	if materialCode == "" || requiredMg <= 0 {
		return FEFOResult{}, fmt.Errorf("%w: требуются material_code и required_mg > 0", ErrInvalidInput)
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if at.IsZero() {
		at = s.now().UTC()
	} else {
		at = at.UTC()
	}

	type candidate struct {
		hu  HandlingUnit
		lot MaterialLot
	}
	candidates := make([]candidate, 0, len(s.hus))
	for _, hu := range s.hus {
		if hu.MaterialCode != materialCode || hu.QuantityMg <= 0 {
			continue
		}
		lot, ok := s.lots[hu.LotID]
		if !ok {
			continue
		}
		// Жёсткая блокировка (Fail-Closed) карантинных, забракованных и просроченных партий.
		if lot.QualityStatus != StatusApproved {
			continue
		}
		if at.After(lot.ExpiryDate.UTC()) {
			continue
		}
		candidates = append(candidates, candidate{hu: hu, lot: lot})
	}

	slices.SortFunc(candidates, func(a, b candidate) int {
		if a.lot.ExpiryDate.Before(b.lot.ExpiryDate) {
			return -1
		}
		if a.lot.ExpiryDate.After(b.lot.ExpiryDate) {
			return 1
		}
		return strings.Compare(a.hu.HUCode, b.hu.HUCode)
	})

	remaining := requiredMg
	items := make([]AllocationItem, 0, len(candidates))
	var allocated int64
	for _, c := range candidates {
		if remaining <= 0 {
			break
		}
		take := min(c.hu.QuantityMg, remaining)
		items = append(items, AllocationItem{
			HUID:        c.hu.ID,
			HUCode:      c.hu.HUCode,
			LotID:       c.lot.ID,
			InternalLot: c.lot.InternalLot,
			ExpiryDate:  c.lot.ExpiryDate,
			AllocatedMg: take,
			AvailableMg: c.hu.QuantityMg,
		})
		allocated += take
		remaining -= take
	}

	if remaining > 0 {
		return FEFOResult{
			MaterialCode: materialCode,
			RequestedMg:  requiredMg,
			AllocatedMg:  allocated,
			Items:        items,
		}, fmt.Errorf("%w: запрошено %d мг, доступно одобренного сырья %d мг", ErrInsufficientStock, requiredMg, allocated)
	}

	return FEFOResult{
		MaterialCode: materialCode,
		RequestedMg:  requiredMg,
		AllocatedMg:  allocated,
		Items:        items,
	}, nil
}

// RecordMovement регистрирует операцию движения сырья (ISSUE_TO_BATCH, RETURN_FROM_BATCH, SCRAP, RECEIPT)
// с проверкой статуса качества (Fail-Closed) и записью в неизменяемый журнал движений и audit_trail.
func (s *Service) RecordMovement(ctx context.Context, principal auth.Principal, req MovementRequest) (Movement, error) {
	if !req.Type.IsValid() {
		return Movement{}, fmt.Errorf("%w: недопустимый тип движения %q", ErrInvalidInput, req.Type)
	}
	if req.QuantityMg <= 0 {
		return Movement{}, fmt.Errorf("%w: quantity_mg должно быть больше нуля", ErrInvalidInput)
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		return Movement{}, fmt.Errorf("%w: обязательно указать причину операции", ErrInvalidInput)
	}
	batchNumber := strings.TrimSpace(req.BatchNumber)
	if (req.Type == MoveIssueToBatch || req.Type == MoveReturnFromBatch) && batchNumber == "" {
		return Movement{}, fmt.Errorf("%w: для производственного движения требуется номер серии batch_number", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	hu, ok := s.hus[strings.TrimSpace(req.HUID)]
	if !ok {
		return Movement{}, ErrHUNotFound
	}
	lot, ok := s.lots[hu.LotID]
	if !ok {
		return Movement{}, ErrLotNotFound
	}

	now := s.now().UTC()
	oldBalance := hu.QuantityMg
	var newBalance int64

	switch req.Type {
	case MoveIssueToBatch:
		if lot.QualityStatus != StatusApproved || now.After(lot.ExpiryDate.UTC()) {
			return Movement{}, fmt.Errorf("%w: партия %s (статус %s, срок годности %s)",
				ErrLotNotApproved, lot.InternalLot, lot.QualityStatus, lot.ExpiryDate.Format("2006-01-02"))
		}
		if hu.QuantityMg < req.QuantityMg {
			return Movement{}, fmt.Errorf("%w: остаток тарного места %s (%d мг) меньше запрашиваемого (%d мг)",
				ErrInsufficientStock, hu.HUCode, hu.QuantityMg, req.QuantityMg)
		}
		newBalance = hu.QuantityMg - req.QuantityMg
	case MoveScrap:
		if hu.QuantityMg < req.QuantityMg {
			return Movement{}, fmt.Errorf("%w: остаток тарного места %s (%d мг) меньше списываемого (%d мг)",
				ErrInsufficientStock, hu.HUCode, hu.QuantityMg, req.QuantityMg)
		}
		newBalance = hu.QuantityMg - req.QuantityMg
	case MoveReturnFromBatch, MoveReceipt:
		newBalance = hu.QuantityMg + req.QuantityMg
	}

	hu.QuantityMg = newBalance
	hu.UpdatedAt = now

	auditRec, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "inventory_movement",
		EntityID:   hu.ID,
		Action:     "INVENTORY_" + string(req.Type),
		OldValue:   map[string]any{"hu_code": hu.HUCode, "balance_mg": oldBalance},
		NewValue:   map[string]any{"hu_code": hu.HUCode, "balance_mg": newBalance, "batch_number": batchNumber, "quantity_mg": req.QuantityMg},
		Reason:     reason,
	})
	if err != nil {
		return Movement{}, err
	}

	if s.store != nil {
		if err := s.store.SaveHU(ctx, hu); err != nil {
			return Movement{}, fmt.Errorf("обновление остатка HU: %w", err)
		}
	}
	s.hus[hu.ID] = hu
	mv := s.appendMovementLocked(ctx, Movement{
		OccurredAt:     now,
		Type:           req.Type,
		HUID:           hu.ID,
		HUCode:         hu.HUCode,
		LotID:          lot.ID,
		InternalLot:    lot.InternalLot,
		MaterialCode:   lot.MaterialCode,
		BatchNumber:    batchNumber,
		QuantityMg:     req.QuantityMg,
		BalanceAfterMg: newBalance,
		ActorGUID:      principal.ID,
		ActorLogin:     principal.Login,
		Reason:         reason,
		AuditRecordID:  auditRec.Seq,
	})
	return mv, nil
}

// ListMovements возвращает историю движений с опциональной фильтрацией.
func (s *Service) ListMovements(_ context.Context, batchNumber, lotID, huID string) []Movement {
	s.mu.RLock()
	defer s.mu.RUnlock()
	batchNumber = strings.TrimSpace(batchNumber)
	lotID = strings.TrimSpace(lotID)
	huID = strings.TrimSpace(huID)

	out := make([]Movement, 0, len(s.movements))
	for _, mv := range s.movements {
		if batchNumber != "" && mv.BatchNumber != batchNumber {
			continue
		}
		if lotID != "" && mv.LotID != lotID && mv.InternalLot != lotID {
			continue
		}
		if huID != "" && mv.HUID != huID && mv.HUCode != huID {
			continue
		}
		out = append(out, mv)
	}
	return out
}

// GetGenealogy формирует отчёт полной прослеживаемости (обратной по серии или прямой по партии/HU).
func (s *Service) GetGenealogy(ctx context.Context, batchNumber, lotID, huID string) (GenealogyReport, error) {
	batchNumber = strings.TrimSpace(batchNumber)
	lotID = strings.TrimSpace(lotID)
	huID = strings.TrimSpace(huID)

	var qType, qID string
	switch {
	case batchNumber != "":
		qType, qID = "BATCH", batchNumber
	case lotID != "":
		qType, qID = "LOT", lotID
	case huID != "":
		qType, qID = "HU", huID
	default:
		return GenealogyReport{}, fmt.Errorf("%w: укажите batch_number, lot_id или hu_id", ErrInvalidInput)
	}

	mvs := s.ListMovements(ctx, batchNumber, lotID, huID)
	batchSet := make(map[string]struct{})
	lotSet := make(map[string]struct{})
	huSet := make(map[string]struct{})
	for _, mv := range mvs {
		if mv.BatchNumber != "" {
			batchSet[mv.BatchNumber] = struct{}{}
		}
		lotSet[mv.InternalLot] = struct{}{}
		huSet[mv.HUCode] = struct{}{}
	}

	return GenealogyReport{
		QueryType:      qType,
		QueryID:        qID,
		RelatedBatches: sortedKeys(batchSet),
		RelatedLots:    sortedKeys(lotSet),
		RelatedHUs:     sortedKeys(huSet),
		Movements:      mvs,
	}, nil
}

func (s *Service) appendMovementLocked(ctx context.Context, mv Movement) Movement {
	if s.store != nil {
		if seq, err := s.store.AppendMovement(ctx, mv); err == nil && seq > 0 {
			mv.Seq = seq
		}
	}
	if mv.Seq == 0 {
		mv.Seq = int64(len(s.movements)) + 1
	}
	s.movements = append(s.movements, mv)
	return mv
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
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
