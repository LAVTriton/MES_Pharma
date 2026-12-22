// Пакет recipes реализует модуль управления мастер-рецептурами (MBR) по стандарту ISA-88:
// жизненный цикл с версионированием (major.minor), неизменяемость утверждённой версии,
// модульные предвалидированные строительные блоки и расчёт компенсации активности АФС (Potency Compensation).
package recipes

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
)

// Lifecycle — статус жизненного цикла версии мастер-рецептуры (ISA-88 MBR).
type Lifecycle string

const (
	StatusDraft      Lifecycle = "DRAFT"
	StatusInReview   Lifecycle = "IN_REVIEW"
	StatusApproved   Lifecycle = "APPROVED"
	StatusSuperseded Lifecycle = "SUPERSEDED"
	StatusObsolete   Lifecycle = "OBSOLETE"
)

// BlockType — тип предвалидированного строительного блока рецептуры.
type BlockType string

const (
	BlockLineClearance    BlockType = "LINE_CLEARANCE"
	BlockWeighAndDispense BlockType = "WEIGH_AND_DISPENSE"
	BlockInProcessControl BlockType = "IN_PROCESS_CONTROL"
	BlockLabelPrinting    BlockType = "LABEL_PRINTING"
	BlockMixing           BlockType = "MIXING"
	BlockPackaging        BlockType = "PACKAGING"
)

// IsValid проверяет допустимость типа строительного блока.
func (b BlockType) IsValid() bool {
	switch b {
	case BlockLineClearance, BlockWeighAndDispense, BlockInProcessControl, BlockLabelPrinting, BlockMixing, BlockPackaging:
		return true
	default:
		return false
	}
}

var (
	ErrInvalidInput         = errors.New("некорректные параметры рецептуры MBR")
	ErrRecipeNotFound       = errors.New("версия рецептуры MBR не найдена")
	ErrDuplicateVersion     = errors.New("указанная версия рецептуры MBR уже существует")
	ErrRecipeImmutable      = errors.New("утверждённая или нечерновая версия рецептуры неизменяема")
	ErrInvalidTransition    = errors.New("недопустимый переход жизненного цикла рецептуры MBR")
	ErrQARoleRequired       = errors.New("утверждение мастер-рецептуры MBR разрешено исключительно роли QA")
	ErrInvalidPotencyParams = errors.New("некорректные параметры расчёта компенсации активности АФС")
)

// ToleranceSpec задаёт допуски навески и технологических параметров в целочисленных миллиграммах.
type ToleranceSpec struct {
	NominalMg       int64   `json:"nominal_mg"`
	TolerancePct    float64 `json:"tolerance_pct,omitempty"`
	ToleranceAbsMg  int64   `json:"tolerance_abs_mg,omitempty"`
	DisplayUnit     string  `json:"display_unit"`
	RequireFourEyes bool    `json:"require_four_eyes"`
}

// BuildingBlock — предвалидированный модульный шаг рецептуры ISA-88.
type BuildingBlock struct {
	Sequence        int               `json:"sequence"`
	Code            string            `json:"code"`
	Type            BlockType         `json:"type"`
	Title           string            `json:"title"`
	MaterialCode    string            `json:"material_code,omitempty"`
	PotencyAdjusted bool              `json:"potency_adjusted,omitempty"`
	PotencyBasis    string            `json:"potency_basis,omitempty"`
	Tolerance       ToleranceSpec     `json:"tolerance"`
	Parameters      map[string]string `json:"parameters,omitempty"`
}

// MasterRecipe — версия мастер-рецептуры (Master Batch Record).
type MasterRecipe struct {
	ID                  string          `json:"id"`
	Code                string          `json:"code"`
	ProductCode         string          `json:"product_code"`
	ProductName         string          `json:"product_name"`
	DosageForm          string          `json:"dosage_form"`
	VersionMajor        int             `json:"version_major"`
	VersionMinor        int             `json:"version_minor"`
	Status              Lifecycle       `json:"status"`
	Blocks              []BuildingBlock `json:"blocks"`
	CreatedBy           string          `json:"created_by"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
	ApprovedBy          string          `json:"approved_by,omitempty"`
	ApprovalSignatureID string          `json:"approval_signature_id,omitempty"`
	ApprovedAt          *time.Time      `json:"approved_at,omitempty"`
}

// VersionString возвращает строковое представление версии major.minor.
func (r MasterRecipe) VersionString() string {
	return fmt.Sprintf("%d.%d", r.VersionMajor, r.VersionMinor)
}

// CreateRecipeRequest — запрос на создание черновика новой версии MBR.
type CreateRecipeRequest struct {
	Code         string          `json:"code"`
	ProductCode  string          `json:"product_code"`
	ProductName  string          `json:"product_name"`
	DosageForm   string          `json:"dosage_form"`
	VersionMajor int             `json:"version_major"`
	VersionMinor int             `json:"version_minor"`
	Blocks       []BuildingBlock `json:"blocks"`
}

// ApproveRequest — запрос на утверждение рецептуры ролью QA с электронной подписью 21 CFR Part 11.
type ApproveRequest struct {
	Reason          string `json:"reason"`
	ReAuthConfirmed bool   `json:"reauth_confirmed"`
	ReAuthProof     string `json:"reauth_proof,omitempty"`
}

// PotencyInput — входные данные для расчёта компенсации активности АФС (Potency / Assay Compensation).
type PotencyInput struct {
	TargetActiveMg  int64   `json:"target_active_mg"`
	AssayPercent    float64 `json:"assay_percent"`
	MoisturePercent float64 `json:"moisture_percent"`
	PotencyBasis    string  `json:"potency_basis"` // AS_IS, ANHYDROUS, DRIED
	TolerancePct    float64 `json:"tolerance_pct,omitempty"`
	ToleranceAbsMg  int64   `json:"tolerance_abs_mg,omitempty"`
}

// PotencyResult — результат расчёта скорректированной массы АФС и допусков взвешивания в целых миллиграммах.
type PotencyResult struct {
	TargetActiveMg         int64   `json:"target_active_mg"`
	EffectivePotencyFactor float64 `json:"effective_potency_factor"`
	CompensatedMassMg      int64   `json:"compensated_mass_mg"`
	MinMassMg              int64   `json:"min_mass_mg"`
	MaxMassMg              int64   `json:"max_mass_mg"`
	ToleranceMg            int64   `json:"tolerance_mg"`
	PotencyBasis           string  `json:"potency_basis"`
	AssayPercent           float64 `json:"assay_percent"`
	MoisturePercent        float64 `json:"moisture_percent"`
	Formula                string  `json:"formula"`
}

// CalculatePotencyCompensatedMass рассчитывает скорректированную массу АФС и границы взвешивания [min_mg, max_mg]
// в целочисленных миллиграммах без накопления ошибок двоичного округления при сравнении.
func CalculatePotencyCompensatedMass(in PotencyInput) (PotencyResult, error) {
	if in.TargetActiveMg <= 0 {
		return PotencyResult{}, fmt.Errorf("%w: target_active_mg должен быть больше нуля", ErrInvalidPotencyParams)
	}
	if in.AssayPercent <= 0 || in.AssayPercent > 100 {
		return PotencyResult{}, fmt.Errorf("%w: assay_percent должен находиться в диапазоне (0; 100]", ErrInvalidPotencyParams)
	}
	if in.MoisturePercent < 0 || in.MoisturePercent >= 100 {
		return PotencyResult{}, fmt.Errorf("%w: moisture_percent должен находиться в диапазоне [0; 100)", ErrInvalidPotencyParams)
	}
	if in.TolerancePct < 0 || in.ToleranceAbsMg < 0 {
		return PotencyResult{}, fmt.Errorf("%w: допуск не может быть отрицательным", ErrInvalidPotencyParams)
	}

	basis := strings.ToUpper(strings.TrimSpace(in.PotencyBasis))
	if basis == "" {
		basis = "AS_IS"
	}

	var (
		factor  float64
		formula string
	)
	switch basis {
	case "AS_IS":
		factor = in.AssayPercent / 100.0
		formula = fmt.Sprintf("M_comp = round(%d / (%.3f / 100)) [AS_IS]", in.TargetActiveMg, in.AssayPercent)
	case "ANHYDROUS", "DRIED":
		factor = (in.AssayPercent / 100.0) * (1.0 - in.MoisturePercent/100.0)
		formula = fmt.Sprintf("M_comp = round(%d / ((%.3f / 100) * (1 - %.3f / 100))) [%s]",
			in.TargetActiveMg, in.AssayPercent, in.MoisturePercent, basis)
	default:
		return PotencyResult{}, fmt.Errorf("%w: неподдерживаемый базис расчёта %q (допустимы AS_IS, ANHYDROUS, DRIED)", ErrInvalidPotencyParams, basis)
	}
	if factor <= 0 {
		return PotencyResult{}, fmt.Errorf("%w: итоговый коэффициент активности должен быть больше нуля", ErrInvalidPotencyParams)
	}

	compensatedMg := int64(math.Round(float64(in.TargetActiveMg) / factor))
	var tolMg int64
	if in.ToleranceAbsMg > 0 {
		tolMg = in.ToleranceAbsMg
	} else if in.TolerancePct > 0 {
		tolMg = int64(math.Round(float64(compensatedMg) * in.TolerancePct / 100.0))
	}

	minMg := compensatedMg - tolMg
	if minMg < 0 {
		minMg = 0
	}
	maxMg := compensatedMg + tolMg

	return PotencyResult{
		TargetActiveMg:         in.TargetActiveMg,
		EffectivePotencyFactor: math.Round(factor*1e6) / 1e6,
		CompensatedMassMg:      compensatedMg,
		MinMassMg:              minMg,
		MaxMassMg:              maxMg,
		ToleranceMg:            tolMg,
		PotencyBasis:           basis,
		AssayPercent:           in.AssayPercent,
		MoisturePercent:        in.MoisturePercent,
		Formula:                formula,
	}, nil
}

// Service управляет жизненным циклом мастер-рецептур MBR и их утверждением.
type Service struct {
	auditSvc *audit.Service
	esignSvc *esign.Service
	now      func() time.Time

	mu      sync.RWMutex
	recipes map[string]MasterRecipe
	store   Store
}

// NewService создаёт сервис управления рецептурами MBR.
func NewService(auditSvc *audit.Service, esignSvc *esign.Service) (*Service, error) {
	if auditSvc == nil {
		return nil, errors.New("для сервиса рецептур требуется audit.Service")
	}
	if esignSvc == nil {
		return nil, errors.New("для сервиса рецептур требуется esign.Service")
	}
	return &Service{
		auditSvc: auditSvc,
		esignSvc: esignSvc,
		now:      func() time.Time { return time.Now().UTC() },
		recipes:  make(map[string]MasterRecipe),
	}, nil
}

// Create регистрирует черновик новой версии мастер-рецептуры (DRAFT).
func (s *Service) Create(ctx context.Context, principal auth.Principal, req CreateRecipeRequest) (MasterRecipe, error) {
	code := strings.TrimSpace(req.Code)
	prodCode := strings.TrimSpace(req.ProductCode)
	prodName := strings.TrimSpace(req.ProductName)
	dosage := strings.ToUpper(strings.TrimSpace(req.DosageForm))
	if code == "" || prodCode == "" || prodName == "" || dosage == "" {
		return MasterRecipe{}, fmt.Errorf("%w: обязательны code, product_code, product_name и dosage_form", ErrInvalidInput)
	}
	if req.VersionMajor < 0 || req.VersionMinor < 0 || (req.VersionMajor == 0 && req.VersionMinor == 0) {
		return MasterRecipe{}, fmt.Errorf("%w: версия рецептуры должна быть больше 0.0", ErrInvalidInput)
	}
	if err := validateBlocks(req.Blocks); err != nil {
		return MasterRecipe{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, existing := range s.recipes {
		if existing.Code == code && existing.VersionMajor == req.VersionMajor && existing.VersionMinor == req.VersionMinor {
			return MasterRecipe{}, fmt.Errorf("%w: %s v%d.%d", ErrDuplicateVersion, code, req.VersionMajor, req.VersionMinor)
		}
	}

	id, err := newUUIDv4()
	if err != nil {
		return MasterRecipe{}, err
	}
	now := s.now().UTC()
	rec := MasterRecipe{
		ID:           id,
		Code:         code,
		ProductCode:  prodCode,
		ProductName:  prodName,
		DosageForm:   dosage,
		VersionMajor: req.VersionMajor,
		VersionMinor: req.VersionMinor,
		Status:       StatusDraft,
		Blocks:       cloneBlocks(req.Blocks),
		CreatedBy:    principal.Login,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	if _, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "mbr_recipe",
		EntityID:   rec.ID,
		Action:     "MBR_CREATED",
		NewValue:   rec,
		Reason:     fmt.Sprintf("Создание черновика рецептуры %s v%s", rec.Code, rec.VersionString()),
	}); err != nil {
		return MasterRecipe{}, err
	}

	if s.store != nil {
		if err := s.store.SaveRecipe(ctx, rec); err != nil {
			return MasterRecipe{}, fmt.Errorf("сохранение рецептуры MBR: %w", err)
		}
	}
	s.recipes[rec.ID] = rec
	return rec, nil
}

// UpdateDraft редактирует строительные блоки рецептуры исключительно в статусе DRAFT.
// Попытка изменения APPROVED/IN_REVIEW/SUPERSEDED/OBSOLETE всегда отклоняется.
func (s *Service) UpdateDraft(ctx context.Context, principal auth.Principal, id string, blocks []BuildingBlock, reason string) (MasterRecipe, error) {
	if err := validateBlocks(blocks); err != nil {
		return MasterRecipe{}, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "Корректировка черновика рецептуры MBR"
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.recipes[strings.TrimSpace(id)]
	if !ok {
		return MasterRecipe{}, ErrRecipeNotFound
	}
	if rec.Status != StatusDraft {
		return MasterRecipe{}, fmt.Errorf("%w: версия %s v%s находится в статусе %s", ErrRecipeImmutable, rec.Code, rec.VersionString(), rec.Status)
	}

	oldRec := rec
	now := s.now().UTC()
	rec.Blocks = cloneBlocks(blocks)
	rec.UpdatedAt = now

	if _, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "mbr_recipe",
		EntityID:   rec.ID,
		Action:     "MBR_DRAFT_UPDATED",
		OldValue:   oldRec,
		NewValue:   rec,
		Reason:     reason,
	}); err != nil {
		return MasterRecipe{}, err
	}

	if s.store != nil {
		if err := s.store.SaveRecipe(ctx, rec); err != nil {
			return MasterRecipe{}, fmt.Errorf("обновление рецептуры MBR: %w", err)
		}
	}
	s.recipes[rec.ID] = rec
	return rec, nil
}

// SubmitForReview переводит черновик рецептуры из DRAFT в IN_REVIEW.
func (s *Service) SubmitForReview(ctx context.Context, principal auth.Principal, id, reason string) (MasterRecipe, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "Передача мастер-рецептуры на проверку в отдел обеспечения качества (QA)"
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.recipes[strings.TrimSpace(id)]
	if !ok {
		return MasterRecipe{}, ErrRecipeNotFound
	}
	if rec.Status != StatusDraft {
		return MasterRecipe{}, fmt.Errorf("%w: перевод в IN_REVIEW возможен только из статуса DRAFT (текущий: %s)", ErrInvalidTransition, rec.Status)
	}

	oldRec := rec
	now := s.now().UTC()
	rec.Status = StatusInReview
	rec.UpdatedAt = now

	if _, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "mbr_recipe",
		EntityID:   rec.ID,
		Action:     "MBR_SUBMITTED_FOR_REVIEW",
		OldValue:   oldRec,
		NewValue:   rec,
		Reason:     reason,
	}); err != nil {
		return MasterRecipe{}, err
	}

	if s.store != nil {
		if err := s.store.SaveRecipe(ctx, rec); err != nil {
			return MasterRecipe{}, fmt.Errorf("сохранение статуса рецептуры MBR: %w", err)
		}
	}
	s.recipes[rec.ID] = rec
	return rec, nil
}

// Approve утверждает версию рецептуры MBR из статуса IN_REVIEW в APPROVED:
// допускается только для роли QA, требует электронную подпись 21 CFR Part 11 (APPROVED_BY),
// автоматически переводит предыдущую APPROVED-версию той же рецептуры в SUPERSEDED.
func (s *Service) Approve(ctx context.Context, principal auth.Principal, id string, req ApproveRequest) (MasterRecipe, error) {
	if !auth.HasAnyRole(principal.Roles, auth.RoleQA) {
		return MasterRecipe{}, ErrQARoleRequired
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		return MasterRecipe{}, fmt.Errorf("%w: требуется обоснование утверждения рецептуры", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.recipes[strings.TrimSpace(id)]
	if !ok {
		return MasterRecipe{}, ErrRecipeNotFound
	}
	if rec.Status != StatusInReview {
		return MasterRecipe{}, fmt.Errorf("%w: утверждение возможно только из статуса IN_REVIEW (текущий: %s)", ErrInvalidTransition, rec.Status)
	}

	payload := fmt.Sprintf("mbr_id=%s;code=%s;version=%s;blocks=%d", rec.ID, rec.Code, rec.VersionString(), len(rec.Blocks))
	sig, err := s.esignSvc.Sign(ctx, principal, esign.SignRequest{
		EntityType:      "mbr_recipe",
		EntityID:        rec.ID,
		Meaning:         esign.MeaningApprovedBy,
		Reason:          reason,
		Payload:         payload,
		ReAuthConfirmed: req.ReAuthConfirmed,
		ReAuthProof:     req.ReAuthProof,
	})
	if err != nil {
		return MasterRecipe{}, err
	}

	now := s.now().UTC()
	// Предыдущая утверждённая версия той же рецептуры переводится в SUPERSEDED.
	for otherID, other := range s.recipes {
		if other.Code == rec.Code && other.ID != rec.ID && other.Status == StatusApproved {
			prevOld := other
			other.Status = StatusSuperseded
			other.UpdatedAt = now
			if s.store != nil {
				if err := s.store.SaveRecipe(ctx, other); err != nil {
					return MasterRecipe{}, fmt.Errorf("обновление предыдущей версии MBR: %w", err)
				}
			}
			s.recipes[otherID] = other
			_, _ = s.auditSvc.RecordEvent(ctx, audit.EventInput{
				OccurredAt: now,
				ActorGUID:  principal.ID,
				ActorLogin: principal.Login,
				ActorRole:  string(principal.PrimaryRole()),
				TerminalID: principal.TerminalID,
				ClientIP:   principal.ClientIP,
				EntityType: "mbr_recipe",
				EntityID:   other.ID,
				Action:     "MBR_SUPERSEDED",
				OldValue:   prevOld,
				NewValue:   other,
				Reason:     fmt.Sprintf("Заменена новой утверждённой версией %s v%s", rec.Code, rec.VersionString()),
			})
		}
	}

	oldRec := rec
	rec.Status = StatusApproved
	rec.ApprovedBy = principal.Login
	rec.ApprovalSignatureID = sig.ID
	rec.ApprovedAt = &now
	rec.UpdatedAt = now

	if _, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: now,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: "mbr_recipe",
		EntityID:   rec.ID,
		Action:     "MBR_APPROVED",
		OldValue:   oldRec,
		NewValue:   rec,
		Reason:     reason,
	}); err != nil {
		return MasterRecipe{}, err
	}

	if s.store != nil {
		if err := s.store.SaveRecipe(ctx, rec); err != nil {
			return MasterRecipe{}, fmt.Errorf("сохранение утверждённой рецептуры MBR: %w", err)
		}
	}
	s.recipes[rec.ID] = rec
	return rec, nil
}

// Get возвращает карточку версии рецептуры MBR по идентификатору.
func (s *Service) Get(_ context.Context, id string) (MasterRecipe, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.recipes[strings.TrimSpace(id)]
	if !ok {
		return MasterRecipe{}, ErrRecipeNotFound
	}
	return rec, nil
}

// List возвращает перечень всех рецептур MBR, отсортированный по коду и версии.
func (s *Service) List(_ context.Context, code string) []MasterRecipe {
	s.mu.RLock()
	defer s.mu.RUnlock()
	code = strings.TrimSpace(code)
	out := make([]MasterRecipe, 0, len(s.recipes))
	for _, r := range s.recipes {
		if code != "" && r.Code != code {
			continue
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b MasterRecipe) int {
		if c := strings.Compare(a.Code, b.Code); c != 0 {
			return c
		}
		if a.VersionMajor != b.VersionMajor {
			return a.VersionMajor - b.VersionMajor
		}
		return a.VersionMinor - b.VersionMinor
	})
	return out
}

func validateBlocks(blocks []BuildingBlock) error {
	if len(blocks) == 0 {
		return fmt.Errorf("%w: рецептура MBR должна содержать хотя бы один строительный блок", ErrInvalidInput)
	}
	for _, b := range blocks {
		if strings.TrimSpace(b.Code) == "" || strings.TrimSpace(b.Title) == "" {
			return fmt.Errorf("%w: для каждого строительного блока обязательны code и title", ErrInvalidInput)
		}
		if !b.Type.IsValid() {
			return fmt.Errorf("%w: недопустимый тип строительного блока %q", ErrInvalidInput, b.Type)
		}
	}
	return nil
}

func cloneBlocks(src []BuildingBlock) []BuildingBlock {
	out := make([]BuildingBlock, len(src))
	for i, b := range src {
		if b.Parameters != nil {
			params := make(map[string]string, len(b.Parameters))
			for k, v := range b.Parameters {
				params[k] = v
			}
			b.Parameters = params
		}
		out[i] = b
	}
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
