// Пакет ebr реализует исполнение электронного маршрутного листа (Electronic Batch Record, eBR),
// контроль параметров внутрипроизводственного контроля (IPC), автоматическую регистрацию и закрытие
// отклонений (Deviations / CAPA), сводку Review by Exception (RBE) и выпуск серий ролью QA
// с электронной подписью 21 CFR Part 11.
package ebr

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/weighdispense"
)

// BatchStatus — статус жизненного цикла производственной серии (eBR).
type BatchStatus string

const (
	BatchPlanned          BatchStatus = "PLANNED"
	BatchInProgress       BatchStatus = "IN_PROGRESS"
	BatchPendingQARelease BatchStatus = "PENDING_QA_RELEASE"
	BatchReleased         BatchStatus = "RELEASED"
	BatchRejected         BatchStatus = "REJECTED"
)

// DeviationSeverity — уровень критичности производственного отклонения.
type DeviationSeverity string

const (
	SeverityMinor    DeviationSeverity = "MINOR"
	SeverityMajor    DeviationSeverity = "MAJOR"
	SeverityCritical DeviationSeverity = "CRITICAL"
)

// IsValid проверяет допустимость уровня критичности отклонения.
func (s DeviationSeverity) IsValid() bool {
	switch s {
	case SeverityMinor, SeverityMajor, SeverityCritical:
		return true
	default:
		return false
	}
}

// DeviationStatus — статус отклонения.
type DeviationStatus string

const (
	DeviationOpen   DeviationStatus = "OPEN"
	DeviationClosed DeviationStatus = "CLOSED"
)

var (
	ErrInvalidInput           = errors.New("некорректные входные параметры eBR")
	ErrBatchNotFound          = errors.New("производственная серия не найдена")
	ErrDuplicateBatchNumber   = errors.New("серия с таким номером уже существует")
	ErrRecipeNotApproved      = errors.New("создание серии допускается исключительно из утверждённой рецептуры MBR (APPROVED)")
	ErrInvalidBatchState      = errors.New("операция недопустима в текущем статусе производственной серии")
	ErrStepNotFound           = errors.New("технологический шаг не найден в мастер-рецептуре серии")
	ErrStepOutOfOrder         = errors.New("нарушена последовательность выполнения технологических шагов eBR")
	ErrStepAlreadyExecuted    = errors.New("технологический шаг уже выполнен и зафиксирован")
	ErrDispenseRequired       = errors.New("шаг дозирования не может быть закрыт без зафиксированной навески в Weigh & Dispense")
	ErrFourEyesRequired       = errors.New("для критического технологического шага требуется второе лицо («четыре глаза»)")
	ErrDeviationNotFound      = errors.New("отклонение не найдено")
	ErrDeviationAlreadyClosed = errors.New("отклонение уже закрыто")
	ErrQARoleRequired         = errors.New("данная операция разрешена исключительно роли QA")
	ErrReleaseBlocked         = errors.New("выпуск серии заблокирован: не выполнены обязательные условия RBE")
)

// BatchOrder — производственный заказ на серию (eBR).
type BatchOrder struct {
	ID                    string      `json:"id"`
	BatchNumber           string      `json:"batch_number"`
	RecipeID              string      `json:"recipe_id"`
	RecipeCode            string      `json:"recipe_code"`
	RecipeVersion         string      `json:"recipe_version"`
	ProductCode           string      `json:"product_code"`
	ProductName           string      `json:"product_name"`
	Status                BatchStatus `json:"status"`
	PrimaryEquipmentID    string      `json:"primary_equipment_id"`
	RoomID                string      `json:"room_id"`
	PlannedSizeMg         int64       `json:"planned_size_mg"`
	RequiredSteps         []string    `json:"required_steps"`
	RequiredDispenseSteps []string    `json:"required_dispense_steps"`
	CreatedBy             string      `json:"created_by"`
	CreatedAt             time.Time   `json:"created_at"`
	StartedAt             *time.Time  `json:"started_at,omitempty"`
	CompletedAt           *time.Time  `json:"completed_at,omitempty"`
	ReleasedAt            *time.Time  `json:"released_at,omitempty"`
	UpdatedAt             time.Time   `json:"updated_at"`
}

// IPCInput — измеренное значение параметра внутрипроизводственного контроля (IPC).
type IPCInput struct {
	Name         string            `json:"name"`
	NumericValue *float64          `json:"numeric_value,omitempty"`
	Min          *float64          `json:"min,omitempty"`
	Max          *float64          `json:"max,omitempty"`
	BoolValue    *bool             `json:"bool_value,omitempty"`
	ExpectedBool *bool             `json:"expected_bool,omitempty"`
	TextValue    string            `json:"text_value,omitempty"`
	ExpectedText string            `json:"expected_text,omitempty"`
	Unit         string            `json:"unit,omitempty"`
	Severity     DeviationSeverity `json:"severity,omitempty"`
}

// IPCResult — результат проверки параметра IPC.
type IPCResult struct {
	Name         string            `json:"name"`
	ActualValue  string            `json:"actual_value"`
	ExpectedSpec string            `json:"expected_spec"`
	Passed       bool              `json:"passed"`
	Severity     DeviationSeverity `json:"severity,omitempty"`
}

// StepRecord — неизменяемая запись выполнения технологического шага eBR.
type StepRecord struct {
	ID                   string      `json:"id"`
	BatchID              string      `json:"batch_id"`
	BatchNumber          string      `json:"batch_number"`
	Sequence             int         `json:"sequence"`
	StepCode             string      `json:"step_code"`
	BlockType            string      `json:"block_type"`
	Title                string      `json:"title"`
	EquipmentID          string      `json:"equipment_id,omitempty"`
	IPCResults           []IPCResult `json:"ipc_results,omitempty"`
	IPCPassed            bool        `json:"ipc_passed"`
	DeviationIDs         []string    `json:"deviation_ids,omitempty"`
	PerformerID          string      `json:"performer_id"`
	PerformerSignatureID string      `json:"performer_signature_id"`
	VerifierID           string      `json:"verifier_id,omitempty"`
	VerifierSignatureID  string      `json:"verifier_signature_id,omitempty"`
	Notes                string      `json:"notes,omitempty"`
	AuditRecordID        int64       `json:"audit_record_id"`
	ExecutedAt           time.Time   `json:"executed_at"`
}

// Deviation — запись производственного отклонения (OOS/OOT или нарушение технологического ограничения).
type Deviation struct {
	ID                    string            `json:"id"`
	DeviationNumber       string            `json:"deviation_number"`
	BatchID               string            `json:"batch_id"`
	BatchNumber           string            `json:"batch_number"`
	StepCode              string            `json:"step_code"`
	Severity              DeviationSeverity `json:"severity"`
	Status                DeviationStatus   `json:"status"`
	Category              string            `json:"category"`
	Description           string            `json:"description"`
	DetectedValue         string            `json:"detected_value,omitempty"`
	ExpectedRange         string            `json:"expected_range,omitempty"`
	OpenedBy              string            `json:"opened_by"`
	OpenedAt              time.Time         `json:"opened_at"`
	CAPAJustification     string            `json:"capa_justification,omitempty"`
	ResolutionAction      string            `json:"resolution_action,omitempty"`
	ResolvedBy            string            `json:"resolved_by,omitempty"`
	ResolutionSignatureID string            `json:"resolution_signature_id,omitempty"`
	ResolvedAt            *time.Time        `json:"resolved_at,omitempty"`
	AuditRecordID         int64             `json:"audit_record_id"`
}

// RBEReport — сводка Review by Exception (RBE) для принятия решения QA о выпуске серии.
type RBEReport struct {
	BatchID                string                         `json:"batch_id"`
	BatchNumber            string                         `json:"batch_number"`
	RecipeCode             string                         `json:"recipe_code"`
	RecipeVersion          string                         `json:"recipe_version"`
	BatchStatus            BatchStatus                    `json:"batch_status"`
	GeneratedAt            time.Time                      `json:"generated_at"`
	TotalSteps             int                            `json:"total_steps"`
	CompletedSteps         int                            `json:"completed_steps"`
	PendingSteps           []string                       `json:"pending_steps"`
	TotalDispenseSteps     int                            `json:"total_dispense_steps"`
	CompletedDispenseSteps int                            `json:"completed_dispense_steps"`
	PendingDispenseSteps   []string                       `json:"pending_dispense_steps"`
	TotalDeviations        int                            `json:"total_deviations"`
	OpenDeviations         int                            `json:"open_deviations"`
	OpenBlockingDeviations int                            `json:"open_blocking_deviations"`
	ReadyForRelease        bool                           `json:"ready_for_release"`
	BlockingReasons        []string                       `json:"blocking_reasons"`
	Deviations             []Deviation                    `json:"deviations"`
	StepRecords            []StepRecord                   `json:"step_records"`
	DispenseRecords        []weighdispense.DispenseRecord `json:"dispense_records"`
	SignatureIDs           []string                       `json:"signature_ids"`
}

// BatchRelease — неизменяемая запись решения QA о выпуске или браковке серии.
type BatchRelease struct {
	ID            string      `json:"id"`
	BatchID       string      `json:"batch_id"`
	BatchNumber   string      `json:"batch_number"`
	Decision      BatchStatus `json:"decision"`
	RBESummary    RBEReport   `json:"rbe_summary"`
	QAActorID     string      `json:"qa_actor_id"`
	QASignatureID string      `json:"qa_signature_id"`
	Reason        string      `json:"reason"`
	AuditRecordID int64       `json:"audit_record_id"`
	ReleasedAt    time.Time   `json:"released_at"`
}

// CreateBatchRequest — запрос на создание производственной серии из утверждённой MBR.
type CreateBatchRequest struct {
	BatchNumber        string `json:"batch_number"`
	RecipeID           string `json:"recipe_id"`
	PrimaryEquipmentID string `json:"primary_equipment_id"`
	PlannedSizeMg      int64  `json:"planned_size_mg"`
}

// StartBatchRequest — запрос на запуск производственной серии.
type StartBatchRequest struct {
	EquipmentID string `json:"equipment_id,omitempty"`
	Note        string `json:"note,omitempty"`
}

// ExecuteStepRequest — запрос на выполнение технологического шага eBR.
type ExecuteStepRequest struct {
	StepCode                string          `json:"step_code"`
	EquipmentID             string          `json:"equipment_id,omitempty"`
	IPCInputs               []IPCInput      `json:"ipc_inputs,omitempty"`
	Notes                   string          `json:"notes,omitempty"`
	Reason                  string          `json:"reason"`
	ReAuthConfirmed         bool            `json:"reauth_confirmed"`
	ReAuthProof             string          `json:"reauth_proof,omitempty"`
	Verifier                *auth.Principal `json:"verifier,omitempty"`
	VerifierReAuthConfirmed bool            `json:"verifier_reauth_confirmed,omitempty"`
	VerifierReAuthProof     string          `json:"verifier_reauth_proof,omitempty"`
}

// ResolveDeviationRequest — запрос QA на закрытие отклонения с обоснованием CAPA и ЭП.
type ResolveDeviationRequest struct {
	CAPAJustification string `json:"capa_justification"`
	ResolutionAction  string `json:"resolution_action"`
	ReAuthConfirmed   bool   `json:"reauth_confirmed"`
	ReAuthProof       string `json:"reauth_proof,omitempty"`
}

// ReleaseBatchRequest — запрос QA на выпуск или браковку серии с ЭП RELEASED_BY.
type ReleaseBatchRequest struct {
	Decision        BatchStatus `json:"decision,omitempty"` // RELEASED (по умолчанию) или REJECTED
	Reason          string      `json:"reason"`
	ReAuthConfirmed bool        `json:"reauth_confirmed"`
	ReAuthProof     string      `json:"reauth_proof,omitempty"`
}

// Service управляет жизненным циклом eBR, IPC, отклонениями, RBE и выпуском серий QA.
type Service struct {
	mu           sync.RWMutex
	now          func() time.Time
	audit        *audit.Service
	esign        *esign.Service
	eq           *equipment.Service
	recipes      *recipes.Service
	wd           *weighdispense.Service
	batches      map[string]BatchOrder
	batchByNum   map[string]string
	batchOrder   []string
	stepsByBatch map[string][]StepRecord
	deviations   map[string]Deviation
	devOrder     []string
	devSeq       int
	releases     map[string]BatchRelease
	store        Store
}

// NewService создаёт сервис исполнения электронного маршрутного листа (eBR).
func NewService(
	auditSvc *audit.Service,
	esignSvc *esign.Service,
	eqSvc *equipment.Service,
	recSvc *recipes.Service,
	wdSvc *weighdispense.Service,
) (*Service, error) {
	if auditSvc == nil || esignSvc == nil || eqSvc == nil || recSvc == nil || wdSvc == nil {
		return nil, errors.New("для ebr.Service требуются audit, esign, equipment, recipes и weighdispense сервисы")
	}
	return &Service{
		now:          func() time.Time { return time.Now().UTC() },
		audit:        auditSvc,
		esign:        esignSvc,
		eq:           eqSvc,
		recipes:      recSvc,
		wd:           wdSvc,
		batches:      make(map[string]BatchOrder),
		batchByNum:   make(map[string]string),
		batchOrder:   make([]string, 0, 16),
		stepsByBatch: make(map[string][]StepRecord),
		deviations:   make(map[string]Deviation),
		devOrder:     make([]string, 0, 16),
		releases:     make(map[string]BatchRelease),
	}, nil
}

// SetClock подменяет источник времени в автотестах.
func (s *Service) SetClock(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn != nil {
		s.now = fn
	}
}

// CreateBatchOrder создаёт производственную серию строго из утверждённой мастер-рецептуры MBR (APPROVED).
func (s *Service) CreateBatchOrder(ctx context.Context, principal auth.Principal, req CreateBatchRequest) (BatchOrder, error) {
	if !auth.HasPermission(principal.Roles, auth.PermBatchExecute) {
		return BatchOrder{}, auth.ErrForbidden
	}
	req.BatchNumber = strings.TrimSpace(req.BatchNumber)
	req.RecipeID = strings.TrimSpace(req.RecipeID)
	req.PrimaryEquipmentID = strings.TrimSpace(req.PrimaryEquipmentID)
	if req.BatchNumber == "" || req.RecipeID == "" || req.PrimaryEquipmentID == "" || req.PlannedSizeMg <= 0 {
		return BatchOrder{}, ErrInvalidInput
	}

	rec, err := s.recipes.Get(ctx, req.RecipeID)
	if err != nil {
		return BatchOrder{}, err
	}
	if rec.Status != recipes.StatusApproved {
		s.auditRejection(ctx, principal, "batch_order", req.BatchNumber, "BATCH_CREATE_REJECTED", ErrRecipeNotApproved.Error())
		return BatchOrder{}, fmt.Errorf("%w (текущий статус: %s)", ErrRecipeNotApproved, rec.Status)
	}

	eq, err := s.eq.GetEquipment(ctx, req.PrimaryEquipmentID)
	if err != nil {
		return BatchOrder{}, err
	}

	id, err := newUUIDv4()
	if err != nil {
		return BatchOrder{}, err
	}
	now := s.now().UTC()

	reqSteps := make([]string, 0, len(rec.Blocks))
	reqDispense := make([]string, 0, len(rec.Blocks))
	for _, b := range rec.Blocks {
		reqSteps = append(reqSteps, b.Code)
		if b.Type == recipes.BlockWeighAndDispense {
			reqDispense = append(reqDispense, b.Code)
		}
	}

	order := BatchOrder{
		ID:                    id,
		BatchNumber:           req.BatchNumber,
		RecipeID:              rec.ID,
		RecipeCode:            rec.Code,
		RecipeVersion:         rec.VersionString(),
		ProductCode:           rec.ProductCode,
		ProductName:           rec.ProductName,
		Status:                BatchPlanned,
		PrimaryEquipmentID:    eq.ID,
		RoomID:                eq.RoomID,
		PlannedSizeMg:         req.PlannedSizeMg,
		RequiredSteps:         reqSteps,
		RequiredDispenseSteps: reqDispense,
		CreatedBy:             principal.ID,
		CreatedAt:             now,
		UpdatedAt:             now,
	}

	s.mu.Lock()
	if _, exists := s.batchByNum[order.BatchNumber]; exists {
		s.mu.Unlock()
		return BatchOrder{}, ErrDuplicateBatchNumber
	}
	if s.store != nil {
		if err := s.store.SaveBatchOrder(ctx, order); err != nil {
			s.mu.Unlock()
			return BatchOrder{}, fmt.Errorf("сохранение производственной серии: %w", err)
		}
	}
	s.batches[order.ID] = order
	s.batchByNum[order.BatchNumber] = order.ID
	s.batchOrder = append(s.batchOrder, order.ID)
	s.mu.Unlock()

	_, _ = s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     "BATCH_ORDER_CREATED",
		EntityType: "batch_order",
		EntityID:   order.ID,
		NewValue:   order,
		Reason:     fmt.Sprintf("Создание серии %s по утверждённой MBR %s v%s", order.BatchNumber, order.RecipeCode, order.RecipeVersion),
	})

	return order, nil
}

// ListBatches возвращает список всех производственных серий.
func (s *Service) ListBatches(_ context.Context) []BatchOrder {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]BatchOrder, 0, len(s.batchOrder))
	for _, id := range s.batchOrder {
		out = append(out, s.batches[id])
	}
	return out
}

// GetBatch возвращает производственную серию по идентификатору.
func (s *Service) GetBatch(_ context.Context, batchID string) (BatchOrder, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.batches[strings.TrimSpace(batchID)]
	if !ok {
		return BatchOrder{}, ErrBatchNotFound
	}
	return b, nil
}

// StartBatch выполняет Fail-Closed проверку готовности оборудования и Line Clearance и переводит серию в IN_PROGRESS.
func (s *Service) StartBatch(ctx context.Context, principal auth.Principal, batchID string, req StartBatchRequest) (BatchOrder, error) {
	if !auth.HasPermission(principal.Roles, auth.PermBatchExecute) {
		return BatchOrder{}, auth.ErrForbidden
	}

	s.mu.RLock()
	batch, ok := s.batches[strings.TrimSpace(batchID)]
	s.mu.RUnlock()
	if !ok {
		return BatchOrder{}, ErrBatchNotFound
	}
	if batch.Status != BatchPlanned {
		return BatchOrder{}, fmt.Errorf("%w: текущий статус %s", ErrInvalidBatchState, batch.Status)
	}

	eqID := strings.TrimSpace(req.EquipmentID)
	if eqID == "" {
		eqID = batch.PrimaryEquipmentID
	}
	now := s.now().UTC()

	// Жёсткий Fail-Closed контроль готовности оборудования (статус чистоты, CHT/DHT, поверка, Line Clearance).
	if _, err := s.eq.ValidateReadyForBatch(ctx, eqID, batch.BatchNumber, now); err != nil {
		s.auditRejection(ctx, principal, "batch_order", batch.ID, "BATCH_START_BLOCKED", err.Error())
		return BatchOrder{}, err
	}

	note := strings.TrimSpace(req.Note)
	if note == "" {
		note = fmt.Sprintf("Запуск серии %s на оборудовании %s", batch.BatchNumber, eqID)
	}
	if _, err := s.eq.RecordBatchUsage(ctx, principal, eqID, batch.BatchNumber, note); err != nil {
		return BatchOrder{}, err
	}

	s.mu.Lock()
	batch = s.batches[batch.ID]
	batch.Status = BatchInProgress
	batch.StartedAt = &now
	batch.UpdatedAt = now
	if s.store != nil {
		if err := s.store.SaveBatchOrder(ctx, batch); err != nil {
			s.mu.Unlock()
			return BatchOrder{}, fmt.Errorf("обновление статуса серии: %w", err)
		}
	}
	s.batches[batch.ID] = batch
	s.mu.Unlock()

	_, _ = s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     "BATCH_STARTED",
		EntityType: "batch_order",
		EntityID:   batch.ID,
		NewValue:   batch,
		Reason:     note,
	})

	return batch, nil
}

// ExecuteStep выполняет очередной технологический шаг eBR в строгой последовательности,
// проверяет параметры IPC, автоматически регистрирует отклонения при OOS/OOT и фиксирует ЭП.
func (s *Service) ExecuteStep(ctx context.Context, principal auth.Principal, batchID string, req ExecuteStepRequest) (StepRecord, []Deviation, error) {
	if !auth.HasPermission(principal.Roles, auth.PermBatchExecute) {
		return StepRecord{}, nil, auth.ErrForbidden
	}

	s.mu.RLock()
	batch, ok := s.batches[strings.TrimSpace(batchID)]
	existingSteps := append([]StepRecord(nil), s.stepsByBatch[strings.TrimSpace(batchID)]...)
	s.mu.RUnlock()
	if !ok {
		return StepRecord{}, nil, ErrBatchNotFound
	}
	if batch.Status != BatchInProgress {
		return StepRecord{}, nil, fmt.Errorf("%w: серия должна быть в статусе IN_PROGRESS (текущий: %s)", ErrInvalidBatchState, batch.Status)
	}

	stepCode := strings.TrimSpace(req.StepCode)
	if stepCode == "" {
		return StepRecord{}, nil, ErrInvalidInput
	}

	rec, err := s.recipes.Get(ctx, batch.RecipeID)
	if err != nil {
		return StepRecord{}, nil, err
	}

	// Находим шаг в MBR и проверяем строгую последовательность выполнения.
	stepIdx := -1
	for i, b := range rec.Blocks {
		if b.Code == stepCode {
			stepIdx = i
			break
		}
	}
	if stepIdx < 0 {
		return StepRecord{}, nil, fmt.Errorf("%w: %s", ErrStepNotFound, stepCode)
	}
	for _, ex := range existingSteps {
		if ex.StepCode == stepCode {
			return StepRecord{}, nil, ErrStepAlreadyExecuted
		}
	}
	if stepIdx != len(existingSteps) {
		expectedCode := rec.Blocks[len(existingSteps)].Code
		return StepRecord{}, nil, fmt.Errorf("%w: ожидается шаг %s, передан %s", ErrStepOutOfOrder, expectedCode, stepCode)
	}

	block := rec.Blocks[stepIdx]
	now := s.now().UTC()
	eqID := strings.TrimSpace(req.EquipmentID)
	if eqID == "" {
		eqID = batch.PrimaryEquipmentID
	}

	// Проверка предусловий для специфических типов строительных блоков.
	switch block.Type {
	case recipes.BlockLineClearance:
		if _, err := s.eq.ValidateReadyForBatch(ctx, eqID, batch.BatchNumber, now); err != nil {
			s.auditRejection(ctx, principal, "batch_order", batch.ID, "EBR_STEP_BLOCKED", err.Error())
			return StepRecord{}, nil, err
		}
	case recipes.BlockWeighAndDispense:
		if !s.wd.HasDispenseForStep(ctx, batch.BatchNumber, block.Code) {
			s.auditRejection(ctx, principal, "batch_order", batch.ID, "EBR_DISPENSE_REQUIRED", ErrDispenseRequired.Error())
			return StepRecord{}, nil, fmt.Errorf("%w: %s", ErrDispenseRequired, block.Code)
		}
	}

	// Проверка правила «четырёх глаз» для критических шагов.
	if block.Tolerance.RequireFourEyes && req.Verifier == nil {
		s.auditRejection(ctx, principal, "batch_order", batch.ID, "EBR_FOUR_EYES_REQUIRED", ErrFourEyesRequired.Error())
		return StepRecord{}, nil, ErrFourEyesRequired
	}

	// Оценка параметров внутрипроизводственного контроля (IPC).
	ipcResults, openedDevs := s.evaluateIPC(batch, block, req.IPCInputs, principal, now)
	ipcPassed := len(openedDevs) == 0

	// Электронная подпись оператора (+ контролёр для критических шагов).
	stepID, err := newUUIDv4()
	if err != nil {
		return StepRecord{}, nil, err
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = fmt.Sprintf("Выполнение шага %s (%s) серии %s", block.Code, block.Title, batch.BatchNumber)
	}
	payload := fmt.Sprintf("ebr-step:%s:%s:%s:ipc=%t", stepID, batch.BatchNumber, block.Code, ipcPassed)

	perfSig, err := s.esign.Sign(ctx, principal, esign.SignRequest{
		EntityType:      "ebr_step",
		EntityID:        stepID,
		Meaning:         esign.MeaningPerformedBy,
		Reason:          reason,
		Payload:         payload,
		ReAuthConfirmed: req.ReAuthConfirmed,
		ReAuthProof:     req.ReAuthProof,
	})
	if err != nil {
		return StepRecord{}, nil, err
	}

	var verifierID, verifierSigID string
	if block.Tolerance.RequireFourEyes {
		verSig, err := s.esign.Cosign(ctx, *req.Verifier, esign.CosignRequest{
			ParentSignatureID: perfSig.ID,
			Meaning:           esign.MeaningVerifiedBy,
			Reason:            fmt.Sprintf("Контроль второго лица («четыре глаза») шага %s серии %s", block.Code, batch.BatchNumber),
			ReAuthConfirmed:   req.VerifierReAuthConfirmed,
			ReAuthProof:       req.VerifierReAuthProof,
		})
		if err != nil {
			return StepRecord{}, nil, err
		}
		verifierID = req.Verifier.ID
		verifierSigID = verSig.ID
	}

	// Сохраняем автоматически сформированные отклонения и пишем их в журнал аудита.
	devIDs := make([]string, 0, len(openedDevs))
	persistedDevs := make([]Deviation, 0, len(openedDevs))
	for _, d := range openedDevs {
		devID, err := newUUIDv4()
		if err != nil {
			return StepRecord{}, nil, err
		}
		s.mu.Lock()
		s.devSeq++
		d.ID = devID
		d.DeviationNumber = fmt.Sprintf("DEV-%d-%04d", now.Year(), s.devSeq)
		s.deviations[d.ID] = d
		s.devOrder = append(s.devOrder, d.ID)
		s.mu.Unlock()

		audDev, err := s.audit.RecordEvent(ctx, audit.EventInput{
			ActorGUID:  principal.ID,
			ActorLogin: principal.Login,
			ActorRole:  string(principal.PrimaryRole()),
			TerminalID: principal.TerminalID,
			ClientIP:   principal.ClientIP,
			Action:     "DEVIATION_OPENED",
			EntityType: "deviation",
			EntityID:   d.ID,
			NewValue:   d,
			Reason:     d.Description,
		})
		if err == nil {
			s.mu.Lock()
			d.AuditRecordID = audDev.Seq
			s.deviations[d.ID] = d
			if s.store != nil {
				_ = s.store.SaveDeviation(ctx, d)
			}
			s.mu.Unlock()
		} else if s.store != nil {
			s.mu.Lock()
			_ = s.store.SaveDeviation(ctx, d)
			s.mu.Unlock()
		}
		devIDs = append(devIDs, d.ID)
		persistedDevs = append(persistedDevs, d)
	}

	stepRec := StepRecord{
		ID:                   stepID,
		BatchID:              batch.ID,
		BatchNumber:          batch.BatchNumber,
		Sequence:             block.Sequence,
		StepCode:             block.Code,
		BlockType:            string(block.Type),
		Title:                block.Title,
		EquipmentID:          eqID,
		IPCResults:           ipcResults,
		IPCPassed:            ipcPassed,
		DeviationIDs:         devIDs,
		PerformerID:          principal.ID,
		PerformerSignatureID: perfSig.ID,
		VerifierID:           verifierID,
		VerifierSignatureID:  verifierSigID,
		Notes:                strings.TrimSpace(req.Notes),
		ExecutedAt:           now,
	}

	audStep, err := s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     "EBR_STEP_EXECUTED",
		EntityType: "ebr_step",
		EntityID:   stepRec.ID,
		NewValue:   stepRec,
		Reason:     reason,
	})
	if err != nil {
		return StepRecord{}, nil, err
	}
	stepRec.AuditRecordID = audStep.Seq

	s.mu.Lock()
	if s.store != nil {
		if err := s.store.AppendStepRecord(ctx, stepRec); err != nil {
			s.mu.Unlock()
			return StepRecord{}, persistedDevs, fmt.Errorf("сохранение шага eBR: %w", err)
		}
	}
	s.stepsByBatch[batch.ID] = append(s.stepsByBatch[batch.ID], stepRec)
	if len(s.stepsByBatch[batch.ID]) == len(rec.Blocks) {
		b := s.batches[batch.ID]
		b.Status = BatchPendingQARelease
		b.CompletedAt = &now
		b.UpdatedAt = now
		if s.store != nil {
			_ = s.store.SaveBatchOrder(ctx, b)
		}
		s.batches[batch.ID] = b
	}
	s.mu.Unlock()

	return stepRec, persistedDevs, nil
}

// ListDeviations возвращает отклонения (с необязательной фильтрацией по batchID и status).
func (s *Service) ListDeviations(_ context.Context, batchID, status string) []Deviation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	batchID = strings.TrimSpace(batchID)
	status = strings.ToUpper(strings.TrimSpace(status))
	out := make([]Deviation, 0, len(s.devOrder))
	for _, id := range s.devOrder {
		d := s.deviations[id]
		if batchID != "" && d.BatchID != batchID && d.BatchNumber != batchID {
			continue
		}
		if status != "" && string(d.Status) != status {
			continue
		}
		out = append(out, d)
	}
	return out
}

// ResolveDeviation закрывает производственное отклонение исключительно ролью QA с ЭП 21 CFR Part 11 и обоснованием CAPA.
func (s *Service) ResolveDeviation(ctx context.Context, principal auth.Principal, deviationID string, req ResolveDeviationRequest) (Deviation, error) {
	if !auth.HasAnyRole(principal.Roles, auth.RoleQA) || !auth.HasPermission(principal.Roles, auth.PermDeviationResolve) {
		s.auditRejection(ctx, principal, "deviation", deviationID, "DEVIATION_RESOLVE_DENIED", ErrQARoleRequired.Error())
		return Deviation{}, ErrQARoleRequired
	}
	req.CAPAJustification = strings.TrimSpace(req.CAPAJustification)
	req.ResolutionAction = strings.TrimSpace(req.ResolutionAction)
	if req.CAPAJustification == "" || req.ResolutionAction == "" {
		return Deviation{}, ErrInvalidInput
	}

	s.mu.RLock()
	dev, ok := s.deviations[strings.TrimSpace(deviationID)]
	s.mu.RUnlock()
	if !ok {
		return Deviation{}, ErrDeviationNotFound
	}
	if dev.Status == DeviationClosed {
		return Deviation{}, ErrDeviationAlreadyClosed
	}

	payload := fmt.Sprintf("deviation-resolve:%s:%s:%s", dev.ID, dev.DeviationNumber, req.ResolutionAction)
	sig, err := s.esign.Sign(ctx, principal, esign.SignRequest{
		EntityType:      "deviation",
		EntityID:        dev.ID,
		Meaning:         esign.MeaningApprovedBy,
		Reason:          fmt.Sprintf("Закрытие отклонения %s (CAPA): %s", dev.DeviationNumber, req.CAPAJustification),
		Payload:         payload,
		ReAuthConfirmed: req.ReAuthConfirmed,
		ReAuthProof:     req.ReAuthProof,
	})
	if err != nil {
		return Deviation{}, err
	}

	now := s.now().UTC()
	oldDev := dev
	dev.Status = DeviationClosed
	dev.CAPAJustification = req.CAPAJustification
	dev.ResolutionAction = req.ResolutionAction
	dev.ResolvedBy = principal.ID
	dev.ResolutionSignatureID = sig.ID
	dev.ResolvedAt = &now

	audRec, err := s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     "DEVIATION_RESOLVED",
		EntityType: "deviation",
		EntityID:   dev.ID,
		OldValue:   oldDev,
		NewValue:   dev,
		Reason:     req.CAPAJustification,
	})
	if err != nil {
		return Deviation{}, err
	}
	dev.AuditRecordID = audRec.Seq

	s.mu.Lock()
	if s.store != nil {
		if err := s.store.SaveDeviation(ctx, dev); err != nil {
			s.mu.Unlock()
			return Deviation{}, fmt.Errorf("сохранение закрытого отклонения: %w", err)
		}
	}
	s.deviations[dev.ID] = dev
	s.mu.Unlock()

	return dev, nil
}

// GetRBEReport формирует сводку Review by Exception (RBE) по серии для решения QA.
func (s *Service) GetRBEReport(ctx context.Context, batchID string) (RBEReport, error) {
	s.mu.RLock()
	batch, ok := s.batches[strings.TrimSpace(batchID)]
	steps := append([]StepRecord(nil), s.stepsByBatch[strings.TrimSpace(batchID)]...)
	devs := make([]Deviation, 0)
	for _, id := range s.devOrder {
		d := s.deviations[id]
		if d.BatchID == batch.ID {
			devs = append(devs, d)
		}
	}
	s.mu.RUnlock()
	if !ok {
		return RBEReport{}, ErrBatchNotFound
	}

	dispRecords := s.wd.ListRecords(ctx, batch.BatchNumber)

	completedStepSet := make(map[string]struct{}, len(steps))
	sigSet := make(map[string]struct{})
	for _, st := range steps {
		completedStepSet[st.StepCode] = struct{}{}
		if st.PerformerSignatureID != "" {
			sigSet[st.PerformerSignatureID] = struct{}{}
		}
		if st.VerifierSignatureID != "" {
			sigSet[st.VerifierSignatureID] = struct{}{}
		}
	}
	pendingSteps := make([]string, 0)
	for _, code := range batch.RequiredSteps {
		if _, ok := completedStepSet[code]; !ok {
			pendingSteps = append(pendingSteps, code)
		}
	}

	completedDispSet := make(map[string]struct{}, len(dispRecords))
	for _, dr := range dispRecords {
		completedDispSet[dr.StepCode] = struct{}{}
		if dr.PerformerSignatureID != "" {
			sigSet[dr.PerformerSignatureID] = struct{}{}
		}
		if dr.VerifierSignatureID != "" {
			sigSet[dr.VerifierSignatureID] = struct{}{}
		}
	}
	pendingDisp := make([]string, 0)
	for _, code := range batch.RequiredDispenseSteps {
		if _, ok := completedDispSet[code]; !ok {
			pendingDisp = append(pendingDisp, code)
		}
	}

	openDevs := 0
	openBlocking := 0
	for _, d := range devs {
		if d.ResolutionSignatureID != "" {
			sigSet[d.ResolutionSignatureID] = struct{}{}
		}
		if d.Status == DeviationOpen {
			openDevs++
			if d.Severity == SeverityMajor || d.Severity == SeverityCritical {
				openBlocking++
			}
		}
	}

	blockingReasons := make([]string, 0)
	if len(pendingSteps) > 0 {
		blockingReasons = append(blockingReasons, fmt.Sprintf("не завершены технологические шаги: %s", strings.Join(pendingSteps, ", ")))
	}
	if len(pendingDisp) > 0 {
		blockingReasons = append(blockingReasons, fmt.Sprintf("не выполнены обязательные навески Weigh & Dispense: %s", strings.Join(pendingDisp, ", ")))
	}
	if openBlocking > 0 {
		blockingReasons = append(blockingReasons, fmt.Sprintf("имеются открытые значительные/критические отклонения (MAJOR/CRITICAL): %d", openBlocking))
	}

	sigIDs := make([]string, 0, len(sigSet))
	for id := range sigSet {
		sigIDs = append(sigIDs, id)
	}
	slices.Sort(sigIDs)

	return RBEReport{
		BatchID:                batch.ID,
		BatchNumber:            batch.BatchNumber,
		RecipeCode:             batch.RecipeCode,
		RecipeVersion:          batch.RecipeVersion,
		BatchStatus:            batch.Status,
		GeneratedAt:            s.now().UTC(),
		TotalSteps:             len(batch.RequiredSteps),
		CompletedSteps:         len(steps),
		PendingSteps:           pendingSteps,
		TotalDispenseSteps:     len(batch.RequiredDispenseSteps),
		CompletedDispenseSteps: len(completedDispSet),
		PendingDispenseSteps:   pendingDisp,
		TotalDeviations:        len(devs),
		OpenDeviations:         openDevs,
		OpenBlockingDeviations: openBlocking,
		ReadyForRelease:        len(blockingReasons) == 0,
		BlockingReasons:        blockingReasons,
		Deviations:             devs,
		StepRecords:            steps,
		DispenseRecords:        dispRecords,
		SignatureIDs:           sigIDs,
	}, nil
}

// ReleaseBatch выполняет выпуск или браковку серии исключительно ролью QA с ЭП 21 CFR Part 11 (RELEASED_BY).
// Выпуск жёстко блокируется при незавершённых шагах, отсутствующих навесках или открытых MAJOR/CRITICAL отклонениях.
func (s *Service) ReleaseBatch(ctx context.Context, principal auth.Principal, batchID string, req ReleaseBatchRequest) (BatchRelease, error) {
	if !auth.HasAnyRole(principal.Roles, auth.RoleQA) || !auth.HasPermission(principal.Roles, auth.PermBatchRelease) {
		s.auditRejection(ctx, principal, "batch_order", batchID, "BATCH_RELEASE_DENIED", ErrQARoleRequired.Error())
		return BatchRelease{}, ErrQARoleRequired
	}
	decision := req.Decision
	if decision == "" {
		decision = BatchReleased
	}
	if decision != BatchReleased && decision != BatchRejected {
		return BatchRelease{}, ErrInvalidInput
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" {
		return BatchRelease{}, ErrInvalidInput
	}

	rbe, err := s.GetRBEReport(ctx, batchID)
	if err != nil {
		return BatchRelease{}, err
	}
	if rbe.BatchStatus == BatchReleased || rbe.BatchStatus == BatchRejected {
		return BatchRelease{}, fmt.Errorf("%w: решение по серии уже принято (%s)", ErrInvalidBatchState, rbe.BatchStatus)
	}
	if decision == BatchReleased && !rbe.ReadyForRelease {
		reason := strings.Join(rbe.BlockingReasons, "; ")
		s.auditRejection(ctx, principal, "batch_order", rbe.BatchID, "BATCH_RELEASE_BLOCKED", reason)
		return BatchRelease{}, fmt.Errorf("%w: %s", ErrReleaseBlocked, reason)
	}

	relID, err := newUUIDv4()
	if err != nil {
		return BatchRelease{}, err
	}
	payload := fmt.Sprintf("batch-release:%s:%s:%s", rbe.BatchID, rbe.BatchNumber, decision)
	sig, err := s.esign.Sign(ctx, principal, esign.SignRequest{
		EntityType:      "batch_release",
		EntityID:        rbe.BatchID,
		Meaning:         esign.MeaningReleasedBy,
		Reason:          req.Reason,
		Payload:         payload,
		ReAuthConfirmed: req.ReAuthConfirmed,
		ReAuthProof:     req.ReAuthProof,
	})
	if err != nil {
		return BatchRelease{}, err
	}

	now := s.now().UTC()
	rbe.BatchStatus = decision
	rel := BatchRelease{
		ID:            relID,
		BatchID:       rbe.BatchID,
		BatchNumber:   rbe.BatchNumber,
		Decision:      decision,
		RBESummary:    rbe,
		QAActorID:     principal.ID,
		QASignatureID: sig.ID,
		Reason:        req.Reason,
		ReleasedAt:    now,
	}

	audRec, err := s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     "BATCH_RELEASED",
		EntityType: "batch_release",
		EntityID:   rel.ID,
		NewValue:   rel,
		Reason:     req.Reason,
	})
	if err != nil {
		return BatchRelease{}, err
	}
	rel.AuditRecordID = audRec.Seq

	s.mu.Lock()
	b := s.batches[rbe.BatchID]
	b.Status = decision
	b.ReleasedAt = &now
	b.UpdatedAt = now
	if s.store != nil {
		if err := s.store.SaveBatchOrder(ctx, b); err != nil {
			s.mu.Unlock()
			return BatchRelease{}, fmt.Errorf("обновление серии при выпуске: %w", err)
		}
		if err := s.store.AppendBatchRelease(ctx, rel); err != nil {
			s.mu.Unlock()
			return BatchRelease{}, fmt.Errorf("сохранение решения о выпуске серии: %w", err)
		}
	}
	s.batches[rbe.BatchID] = b
	s.releases[rbe.BatchID] = rel
	s.mu.Unlock()

	return rel, nil
}

func (s *Service) evaluateIPC(batch BatchOrder, block recipes.BuildingBlock, inputs []IPCInput, principal auth.Principal, now time.Time) ([]IPCResult, []Deviation) {
	results := make([]IPCResult, 0, len(inputs))
	devs := make([]Deviation, 0)

	// Ограничения, заданные в параметрах блока рецептуры MBR, имеют приоритет над переданными клиентом.
	recipeMin, hasRecipeMin := parseParamFloat(block.Parameters, "ipc_min")
	recipeMax, hasRecipeMax := parseParamFloat(block.Parameters, "ipc_max")
	recipeBool, hasRecipeBool := parseParamBool(block.Parameters, "ipc_expected_bool")
	recipeSev := DeviationSeverity(strings.ToUpper(strings.TrimSpace(block.Parameters["ipc_severity"])))
	if !recipeSev.IsValid() {
		recipeSev = SeverityMajor
	}

	for _, in := range inputs {
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = block.Parameters["ipc_name"]
			if name == "" {
				name = "IPC"
			}
		}
		sev := in.Severity
		if !sev.IsValid() {
			sev = recipeSev
		}

		if in.NumericValue != nil {
			val := *in.NumericValue
			minPtr, maxPtr := in.Min, in.Max
			if hasRecipeMin {
				v := recipeMin
				minPtr = &v
			}
			if hasRecipeMax {
				v := recipeMax
				maxPtr = &v
			}
			passed := true
			if minPtr != nil && val < *minPtr {
				passed = false
			}
			if maxPtr != nil && val > *maxPtr {
				passed = false
			}
			actual := fmt.Sprintf("%.3f %s", val, strings.TrimSpace(in.Unit))
			expected := formatRange(minPtr, maxPtr, in.Unit)
			res := IPCResult{Name: name, ActualValue: strings.TrimSpace(actual), ExpectedSpec: expected, Passed: passed}
			if !passed {
				res.Severity = sev
				devs = append(devs, Deviation{
					BatchID:       batch.ID,
					BatchNumber:   batch.BatchNumber,
					StepCode:      block.Code,
					Severity:      sev,
					Status:        DeviationOpen,
					Category:      "IPC_OOS",
					Description:   fmt.Sprintf("Выход параметра IPC «%s» за пределы допуска на шаге %s: %s (норма %s)", name, block.Code, res.ActualValue, expected),
					DetectedValue: res.ActualValue,
					ExpectedRange: expected,
					OpenedBy:      principal.ID,
					OpenedAt:      now,
				})
			}
			results = append(results, res)
			continue
		}

		if in.BoolValue != nil {
			exp := true
			if in.ExpectedBool != nil {
				exp = *in.ExpectedBool
			}
			if hasRecipeBool {
				exp = recipeBool
			}
			passed := *in.BoolValue == exp
			res := IPCResult{
				Name:         name,
				ActualValue:  strconv.FormatBool(*in.BoolValue),
				ExpectedSpec: strconv.FormatBool(exp),
				Passed:       passed,
			}
			if !passed {
				res.Severity = sev
				devs = append(devs, Deviation{
					BatchID:       batch.ID,
					BatchNumber:   batch.BatchNumber,
					StepCode:      block.Code,
					Severity:      sev,
					Status:        DeviationOpen,
					Category:      "IPC_CHECK_FAILED",
					Description:   fmt.Sprintf("Несоответствие булевой проверки IPC «%s» на шаге %s", name, block.Code),
					DetectedValue: res.ActualValue,
					ExpectedRange: res.ExpectedSpec,
					OpenedBy:      principal.ID,
					OpenedAt:      now,
				})
			}
			results = append(results, res)
			continue
		}

		if in.TextValue != "" && in.ExpectedText != "" {
			passed := strings.EqualFold(strings.TrimSpace(in.TextValue), strings.TrimSpace(in.ExpectedText))
			res := IPCResult{
				Name:         name,
				ActualValue:  strings.TrimSpace(in.TextValue),
				ExpectedSpec: strings.TrimSpace(in.ExpectedText),
				Passed:       passed,
			}
			if !passed {
				res.Severity = sev
				devs = append(devs, Deviation{
					BatchID:       batch.ID,
					BatchNumber:   batch.BatchNumber,
					StepCode:      block.Code,
					Severity:      sev,
					Status:        DeviationOpen,
					Category:      "IPC_TEXT_MISMATCH",
					Description:   fmt.Sprintf("Несоответствие текстового параметра IPC «%s» на шаге %s", name, block.Code),
					DetectedValue: res.ActualValue,
					ExpectedRange: res.ExpectedSpec,
					OpenedBy:      principal.ID,
					OpenedAt:      now,
				})
			}
			results = append(results, res)
		}
	}

	return results, devs
}

func parseParamFloat(params map[string]string, key string) (float64, bool) {
	if params == nil {
		return 0, false
	}
	raw, ok := params[key]
	if !ok || strings.TrimSpace(raw) == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func parseParamBool(params map[string]string, key string) (bool, bool) {
	if params == nil {
		return false, false
	}
	raw, ok := params[key]
	if !ok || strings.TrimSpace(raw) == "" {
		return false, false
	}
	v, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return false, false
	}
	return v, true
}

func formatRange(minPtr, maxPtr *float64, unit string) string {
	u := strings.TrimSpace(unit)
	switch {
	case minPtr != nil && maxPtr != nil:
		return strings.TrimSpace(fmt.Sprintf("[%.3f..%.3f] %s", *minPtr, *maxPtr, u))
	case minPtr != nil:
		return strings.TrimSpace(fmt.Sprintf(">= %.3f %s", *minPtr, u))
	case maxPtr != nil:
		return strings.TrimSpace(fmt.Sprintf("<= %.3f %s", *maxPtr, u))
	default:
		return "без ограничений"
	}
}

func (s *Service) auditRejection(ctx context.Context, principal auth.Principal, entityType, entityID, action, reason string) {
	_, _ = s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     action,
		EntityType: entityType,
		EntityID:   entityID,
		Reason:     reason,
	})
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
