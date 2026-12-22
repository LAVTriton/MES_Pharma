// Пакет weighdispense реализует модуль взвешивания и дозирования сырья (Weigh & Dispense)
// с Fail-Closed контролем готовности весов, расчётом компенсации активности АФС (Potency Compensation),
// проверкой FEFO/статуса качества, правилом «четырёх глаз», списанием сырья в прослеживаемость Genealogy
// и генерацией этикеток ZPL через шлюз производственного оборудования device-gateway.
package weighdispense

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
)

const maxGatewayResponseBytes = 1 << 20

var (
	// ErrOutOfTolerance — масса навески вне допусков рецептуры.
	ErrOutOfTolerance = errors.New("масса навески вне допусков рецептуры")
	// ErrUnstableReading — показание весов нестабильно и отклонено (Fail-Closed).
	ErrUnstableReading = errors.New("показание весов нестабильно")
	// ErrInvalidInput — некорректные входные параметры операции дозирования.
	ErrInvalidInput = errors.New("некорректные параметры операции взвешивания и дозирования")
	// ErrRecipeNotApproved — попытка дозирования по неутверждённой версии MBR.
	ErrRecipeNotApproved = errors.New("дозирование допускается исключительно по утверждённой рецептуре (APPROVED)")
	// ErrStepNotFound — шаг взвешивания не найден в мастер-рецептуре.
	ErrStepNotFound = errors.New("шаг взвешивания не найден в рецептуре MBR")
	// ErrMaterialMismatch — выбранное тарное место не соответствует коду сырья рецептуры.
	ErrMaterialMismatch = errors.New("код сырья тарного места не соответствует рецептуре")
	// ErrLotNotApproved — партия сырья не имеет статуса APPROVED или просрочена.
	ErrLotNotApproved = errors.New("партия сырья не допущена к производству (требуется статус APPROVED и действующий срок годности)")
	// ErrFEFOViolation — нарушено правило FEFO при выборе тарного места.
	ErrFEFOViolation = errors.New("нарушение правила FEFO: для данного сырья имеется допущенная партия с более ранним сроком годности")
	// ErrFourEyesRequired — для активного или критического компонента требуется подтверждение второго лица.
	ErrFourEyesRequired = errors.New("для данного компонента требуется двойная электронная подпись («четыре глаза»)")
	// ErrDeviceUnavailable — весы или принтер этикеток недоступны (Fail-Closed).
	ErrDeviceUnavailable = errors.New("производственное оборудование (весы или принтер) недоступно")
)

// Dispensation — совместимая структура результата отвеса навески (базовый контракт Этапа 1).
type Dispensation struct {
	OrderID    string
	MaterialID string
	SourceHU   string
	TargetHU   string
	Net        float64
	Tare       float64
	Gross      float64
	Unit       string
	RawFrame   []byte
	ScaleID    string
	WeighedAt  time.Time
}

// CheckTolerance проверяет массу нетто на соответствие допускам (базовый контракт Этапа 1).
func CheckTolerance(net, minQty, maxQty float64) error {
	if net < minQty || net > maxQty {
		return ErrOutOfTolerance
	}
	return nil
}

// ScaleReading — показание весов с исходной телеграммой (принцип Original, ALCOA+).
type ScaleReading struct {
	ScaleID   string    `json:"scale_id"`
	Stable    bool      `json:"stable"`
	NetMg     int64     `json:"net_mg"`
	TareMg    int64     `json:"tare_mg"`
	GrossMg   int64     `json:"gross_mg"`
	Unit      string    `json:"unit"`
	RawFrame  string    `json:"raw_frame"`
	Timestamp time.Time `json:"timestamp"`
}

// PrintReceipt — подтверждение отправки этикетки ZPL на принтер.
type PrintReceipt struct {
	JobID     string    `json:"job_id"`
	PrinterID string    `json:"printer_id"`
	Language  string    `json:"language"`
	Bytes     int       `json:"bytes"`
	PrintedAt time.Time `json:"printed_at"`
}

// ScaleClient — интерфейс получения стабильного показания массы от весов (через device-gateway или стенд).
type ScaleClient interface {
	ReadStable(ctx context.Context, scaleID string) (ScaleReading, error)
}

// LabelPrinterClient — интерфейс печати этикеток ZPL на тарные места.
type LabelPrinterClient interface {
	PrintZPL(ctx context.Context, printerID, jobID, zpl string) (PrintReceipt, error)
}

// HTTPGatewayClient реализует ScaleClient и LabelPrinterClient по HTTP JSON API к device-gateway.
type HTTPGatewayClient struct {
	baseURL string
	client  *http.Client
}

// NewHTTPGatewayClient создаёт HTTP-клиент шлюза оборудования.
func NewHTTPGatewayClient(baseURL string, timeout time.Duration) (*HTTPGatewayClient, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("некорректный URL шлюза оборудования device-gateway")
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &HTTPGatewayClient{
		baseURL: strings.TrimRight(parsed.String(), "/"),
		client: &http.Client{
			Timeout: timeout,
		},
	}, nil
}

func (c *HTTPGatewayClient) ReadStable(ctx context.Context, scaleID string) (ScaleReading, error) {
	payload, err := json.Marshal(map[string]any{
		"scale_id":   strings.TrimSpace(scaleID),
		"timeout_ms": 3000,
	})
	if err != nil {
		return ScaleReading{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/scales/read", bytes.NewReader(payload))
	if err != nil {
		return ScaleReading{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return ScaleReading{}, fmt.Errorf("%w: %v", ErrDeviceUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxGatewayResponseBytes))
	if err != nil {
		return ScaleReading{}, fmt.Errorf("%w: %v", ErrDeviceUnavailable, err)
	}
	if resp.StatusCode == http.StatusConflict {
		return ScaleReading{ScaleID: scaleID, Stable: false}, ErrUnstableReading
	}
	if resp.StatusCode != http.StatusOK {
		return ScaleReading{}, fmt.Errorf("%w: HTTP %d", ErrDeviceUnavailable, resp.StatusCode)
	}
	var out ScaleReading
	if err := json.Unmarshal(raw, &out); err != nil {
		return ScaleReading{}, fmt.Errorf("некорректный ответ device-gateway: %w", err)
	}
	if !out.Stable {
		return out, ErrUnstableReading
	}
	return out, nil
}

func (c *HTTPGatewayClient) PrintZPL(ctx context.Context, printerID, jobID, zpl string) (PrintReceipt, error) {
	payload, err := json.Marshal(map[string]any{
		"printer_id": strings.TrimSpace(printerID),
		"job_id":     strings.TrimSpace(jobID),
		"language":   "ZPL",
		"payload":    zpl,
	})
	if err != nil {
		return PrintReceipt{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/printers/print", bytes.NewReader(payload))
	if err != nil {
		return PrintReceipt{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return PrintReceipt{}, fmt.Errorf("%w: %v", ErrDeviceUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxGatewayResponseBytes))
	if err != nil {
		return PrintReceipt{}, fmt.Errorf("%w: %v", ErrDeviceUnavailable, err)
	}
	if resp.StatusCode != http.StatusOK {
		return PrintReceipt{}, fmt.Errorf("%w: ошибка печати HTTP %d", ErrDeviceUnavailable, resp.StatusCode)
	}
	var receipt PrintReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return PrintReceipt{}, fmt.Errorf("некорректный ответ печати device-gateway: %w", err)
	}
	return receipt, nil
}

// SimulatedDeviceClient — локальный проверочный адаптер весов и принтера этикеток для DEV и автотестов.
type SimulatedDeviceClient struct {
	mu       sync.RWMutex
	readings map[string]ScaleReading
	printed  []PrintJobRecord
}

// PrintJobRecord хранит отправленное задание печати в локальном адаптере.
type PrintJobRecord struct {
	Receipt PrintReceipt
	ZPL     string
}

// NewSimulatedDeviceClient создаёт локальный проверочный адаптер оборудования.
func NewSimulatedDeviceClient() *SimulatedDeviceClient {
	return &SimulatedDeviceClient{
		readings: make(map[string]ScaleReading),
		printed:  make([]PrintJobRecord, 0, 16),
	}
}

// SetReading задаёт текущее показание весов для указанного идентификатора оборудования.
func (s *SimulatedDeviceClient) SetReading(scaleID string, r ScaleReading) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.ScaleID == "" {
		r.ScaleID = scaleID
	}
	if r.Unit == "" {
		r.Unit = "g"
	}
	if r.GrossMg == 0 && r.NetMg > 0 {
		r.GrossMg = r.NetMg + r.TareMg
	}
	if r.RawFrame == "" {
		flag := "S"
		if !r.Stable {
			flag = "U"
		}
		r.RawFrame = fmt.Sprintf("SI %s %9.3f g\r\n", flag, float64(r.NetMg)/1000.0)
	}
	if r.Timestamp.IsZero() {
		r.Timestamp = time.Now().UTC()
	}
	s.readings[scaleID] = r
}

func (s *SimulatedDeviceClient) ReadStable(_ context.Context, scaleID string) (ScaleReading, error) {
	s.mu.RLock()
	r, ok := s.readings[strings.TrimSpace(scaleID)]
	s.mu.RUnlock()
	if !ok {
		return ScaleReading{}, fmt.Errorf("%w: нет активного показания для весов %s", ErrDeviceUnavailable, scaleID)
	}
	if !r.Stable {
		return r, ErrUnstableReading
	}
	return r, nil
}

func (s *SimulatedDeviceClient) PrintZPL(_ context.Context, printerID, jobID, zpl string) (PrintReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	receipt := PrintReceipt{
		JobID:     jobID,
		PrinterID: printerID,
		Language:  "ZPL",
		Bytes:     len(zpl),
		PrintedAt: time.Now().UTC(),
	}
	s.printed = append(s.printed, PrintJobRecord{Receipt: receipt, ZPL: zpl})
	return receipt, nil
}

// PrintedJobs возвращает копию журнала отправленных ZPL-этикеток.
func (s *SimulatedDeviceClient) PrintedJobs() []PrintJobRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PrintJobRecord, len(s.printed))
	copy(out, s.printed)
	return out
}

// FailClosedDeviceClient используется в PROD при отсутствии настроенного MES_DEVICE_GATEWAY_URL.
type FailClosedDeviceClient struct{}

func (FailClosedDeviceClient) ReadStable(context.Context, string) (ScaleReading, error) {
	return ScaleReading{}, fmt.Errorf("%w: не задан MES_DEVICE_GATEWAY_URL", ErrDeviceUnavailable)
}

func (FailClosedDeviceClient) PrintZPL(context.Context, string, string, string) (PrintReceipt, error) {
	return PrintReceipt{}, fmt.Errorf("%w: не задан MES_DEVICE_GATEWAY_URL", ErrDeviceUnavailable)
}

// DispenseRecord — неизменяемая запись выполненной навески сырья.
type DispenseRecord struct {
	ID                   string    `json:"id"`
	BatchID              string    `json:"batch_id,omitempty"`
	BatchNumber          string    `json:"batch_number"`
	RecipeID             string    `json:"recipe_id"`
	StepCode             string    `json:"step_code"`
	MaterialCode         string    `json:"material_code"`
	LotID                string    `json:"lot_id"`
	InternalLot          string    `json:"internal_lot"`
	HUID                 string    `json:"hu_id"`
	HUCode               string    `json:"hu_code"`
	ScaleID              string    `json:"scale_id"`
	TargetActiveMg       int64     `json:"target_active_mg"`
	CompensatedTargetMg  int64     `json:"compensated_target_mg"`
	MinMg                int64     `json:"min_mg"`
	MaxMg                int64     `json:"max_mg"`
	NetMg                int64     `json:"net_mg"`
	TareMg               int64     `json:"tare_mg"`
	GrossMg              int64     `json:"gross_mg"`
	Unit                 string    `json:"unit"`
	Stable               bool      `json:"stable"`
	RawFrame             string    `json:"raw_frame"`
	ZPLLabel             string    `json:"zpl_label"`
	LabelJobID           string    `json:"label_job_id"`
	InventoryMovementSeq int64     `json:"inventory_movement_seq"`
	PerformerID          string    `json:"performer_id"`
	PerformerSignatureID string    `json:"performer_signature_id"`
	VerifierID           string    `json:"verifier_id,omitempty"`
	VerifierSignatureID  string    `json:"verifier_signature_id,omitempty"`
	AuditRecordID        int64     `json:"audit_record_id"`
	WeighedAt            time.Time `json:"weighed_at"`
}

// DispenseRequest — запрос на выполнение взвешивания и дозирования компонента.
type DispenseRequest struct {
	BatchID                 string          `json:"batch_id,omitempty"`
	BatchNumber             string          `json:"batch_number"`
	RecipeID                string          `json:"recipe_id"`
	StepCode                string          `json:"step_code"`
	HUID                    string          `json:"hu_id"`
	ScaleID                 string          `json:"scale_id"`
	PrinterID               string          `json:"printer_id,omitempty"`
	Reason                  string          `json:"reason"`
	ReAuthConfirmed         bool            `json:"reauth_confirmed"`
	ReAuthProof             string          `json:"reauth_proof,omitempty"`
	Verifier                *auth.Principal `json:"verifier,omitempty"`
	VerifierReAuthConfirmed bool            `json:"verifier_reauth_confirmed,omitempty"`
	VerifierReAuthProof     string          `json:"verifier_reauth_proof,omitempty"`
}

// Service координирует операции взвешивания и дозирования сырья.
type Service struct {
	mu      sync.RWMutex
	now     func() time.Time
	audit   *audit.Service
	esign   *esign.Service
	eq      *equipment.Service
	recipes *recipes.Service
	inv     *inventory.Service
	scales  ScaleClient
	printer LabelPrinterClient
	records []DispenseRecord
	store   Store
}

// NewService создаёт сервис взвешивания и дозирования.
func NewService(
	auditSvc *audit.Service,
	esignSvc *esign.Service,
	eqSvc *equipment.Service,
	recSvc *recipes.Service,
	invSvc *inventory.Service,
	scaleClient ScaleClient,
	printerClient LabelPrinterClient,
) (*Service, error) {
	if auditSvc == nil || esignSvc == nil || eqSvc == nil || recSvc == nil || invSvc == nil {
		return nil, errors.New("для weighdispense.Service требуются audit, esign, equipment, recipes и inventory сервисы")
	}
	if scaleClient == nil || printerClient == nil {
		return nil, errors.New("для weighdispense.Service требуются клиенты весов и принтера этикеток")
	}
	return &Service{
		now:     func() time.Time { return time.Now().UTC() },
		audit:   auditSvc,
		esign:   esignSvc,
		eq:      eqSvc,
		recipes: recSvc,
		inv:     invSvc,
		scales:  scaleClient,
		printer: printerClient,
		records: make([]DispenseRecord, 0, 32),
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

// Dispense выполняет полный GMP-цикл взвешивания и дозирования:
// 1) проверка прав и утверждённой рецептуры MBR;
// 2) Fail-Closed проверка готовности весов (статус, CHT/DHT, поверка, Line Clearance);
// 3) проверка партии/HU (соответствие сырья, статус APPROVED, срок годности, правило FEFO);
// 4) расчёт целевой массы (Potency Compensation) и допусков [min_mg, max_mg];
// 5) получение стабильного показания весов и контроль допуска;
// 6) электронная подпись оператора (+ второе лицо «четыре глаза» для активных/критических компонентов);
// 7) списание сырья ISSUE_TO_BATCH в Genealogy;
// 8) генерация и печать этикетки ZPL;
// 9) запись в неизменяемый журнал навесок и audit_trail.
func (s *Service) Dispense(ctx context.Context, performer auth.Principal, req DispenseRequest) (DispenseRecord, error) {
	if !auth.HasPermission(performer.Roles, auth.PermWeighDispense) {
		s.auditRejection(ctx, performer, req.BatchNumber, "WEIGH_DISPENSE_DENIED", "недостаточно прав доступа для дозирования")
		return DispenseRecord{}, auth.ErrForbidden
	}

	req.BatchNumber = strings.TrimSpace(req.BatchNumber)
	req.RecipeID = strings.TrimSpace(req.RecipeID)
	req.StepCode = strings.TrimSpace(req.StepCode)
	req.HUID = strings.TrimSpace(req.HUID)
	req.ScaleID = strings.TrimSpace(req.ScaleID)
	req.PrinterID = strings.TrimSpace(req.PrinterID)
	if req.PrinterID == "" {
		req.PrinterID = "PR-01"
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.BatchNumber == "" || req.RecipeID == "" || req.StepCode == "" || req.HUID == "" || req.ScaleID == "" {
		return DispenseRecord{}, ErrInvalidInput
	}
	if req.Reason == "" {
		req.Reason = fmt.Sprintf("Взвешивание компонента %s для серии %s", req.StepCode, req.BatchNumber)
	}

	now := s.now().UTC()

	// 1. Загрузка и проверка утверждённой рецептуры MBR и шага взвешивания.
	rec, err := s.recipes.Get(ctx, req.RecipeID)
	if err != nil {
		return DispenseRecord{}, err
	}
	if rec.Status != recipes.StatusApproved {
		s.auditRejection(ctx, performer, req.BatchNumber, "WEIGH_DISPENSE_REJECTED", ErrRecipeNotApproved.Error())
		return DispenseRecord{}, ErrRecipeNotApproved
	}
	var block recipes.BuildingBlock
	found := false
	for _, b := range rec.Blocks {
		if b.Code == req.StepCode && b.Type == recipes.BlockWeighAndDispense {
			block = b
			found = true
			break
		}
	}
	if !found {
		return DispenseRecord{}, fmt.Errorf("%w: %s", ErrStepNotFound, req.StepCode)
	}

	// 2. Fail-Closed проверка готовности весов (статус чистоты, CHT/DHT, поверка, Line Clearance).
	if _, err := s.eq.ValidateReadyForBatch(ctx, req.ScaleID, req.BatchNumber, now); err != nil {
		s.auditRejection(ctx, performer, req.ScaleID, "WEIGH_DISPENSE_SCALE_BLOCKED", err.Error())
		return DispenseRecord{}, err
	}

	// 3. Проверка тарного места (HU) и партии сырья (статус APPROVED, срок годности, FEFO).
	hu, err := s.inv.GetHU(ctx, req.HUID)
	if err != nil {
		return DispenseRecord{}, err
	}
	lot, err := s.inv.GetLot(ctx, hu.LotID)
	if err != nil {
		return DispenseRecord{}, err
	}
	if block.MaterialCode != "" && hu.MaterialCode != block.MaterialCode {
		s.auditRejection(ctx, performer, hu.ID, "WEIGH_DISPENSE_MATERIAL_MISMATCH", ErrMaterialMismatch.Error())
		return DispenseRecord{}, fmt.Errorf("%w: ожидалось %s, получено %s", ErrMaterialMismatch, block.MaterialCode, hu.MaterialCode)
	}
	if lot.QualityStatus != inventory.StatusApproved || !now.Before(lot.ExpiryDate.UTC()) {
		s.auditRejection(ctx, performer, lot.ID, "WEIGH_DISPENSE_LOT_BLOCKED", ErrLotNotApproved.Error())
		return DispenseRecord{}, ErrLotNotApproved
	}

	// 4. Расчёт целевой массы (Potency / Assay Compensation) и допусков [min_mg, max_mg].
	targetActiveMg := block.Tolerance.NominalMg
	compensatedMg, minMg, maxMg, err := computeTargetAndBounds(block, lot)
	if err != nil {
		return DispenseRecord{}, err
	}

	// Проверка соблюдения FEFO: выбранное тарное место должно относиться к самой ранней по сроку годности допущенной партии.
	fefoRes, err := s.inv.AllocateFEFO(ctx, hu.MaterialCode, minMg, now)
	if err != nil {
		s.auditRejection(ctx, performer, hu.ID, "WEIGH_DISPENSE_FEFO_BLOCKED", err.Error())
		return DispenseRecord{}, err
	}
	if len(fefoRes.Items) > 0 {
		earliestExpiry := fefoRes.Items[0].ExpiryDate.UTC()
		if lot.ExpiryDate.UTC().After(earliestExpiry) {
			s.auditRejection(ctx, performer, hu.ID, "WEIGH_DISPENSE_FEFO_VIOLATION", ErrFEFOViolation.Error())
			return DispenseRecord{}, ErrFEFOViolation
		}
	}

	// 5. Получение стабильного показания с весов (Fail-Closed).
	reading, err := s.scales.ReadStable(ctx, req.ScaleID)
	if err != nil {
		s.auditRejection(ctx, performer, req.ScaleID, "WEIGH_DISPENSE_SCALE_ERROR", err.Error())
		return DispenseRecord{}, err
	}
	if !reading.Stable {
		s.auditRejection(ctx, performer, req.ScaleID, "WEIGH_DISPENSE_UNSTABLE", ErrUnstableReading.Error())
		return DispenseRecord{}, ErrUnstableReading
	}
	if reading.NetMg < minMg || reading.NetMg > maxMg {
		msg := fmt.Sprintf("получено %d мг при допуске [%d..%d] мг", reading.NetMg, minMg, maxMg)
		s.auditRejection(ctx, performer, req.BatchNumber, "WEIGH_DISPENSE_OUT_OF_TOLERANCE", msg)
		return DispenseRecord{}, fmt.Errorf("%w: %s", ErrOutOfTolerance, msg)
	}

	// 6. Электронная подпись оператора (+ правило «четырёх глаз» для критических/активных компонентов).
	requireFourEyes := block.Tolerance.RequireFourEyes || block.PotencyAdjusted
	if requireFourEyes && req.Verifier == nil {
		s.auditRejection(ctx, performer, req.BatchNumber, "WEIGH_DISPENSE_FOUR_EYES_REQUIRED", ErrFourEyesRequired.Error())
		return DispenseRecord{}, ErrFourEyesRequired
	}

	recID, err := newUUIDv4()
	if err != nil {
		return DispenseRecord{}, err
	}
	signPayload := fmt.Sprintf("dispense:%s:%s:%s:%s:%d", recID, req.BatchNumber, block.Code, hu.ID, reading.NetMg)

	perfSig, err := s.esign.Sign(ctx, performer, esign.SignRequest{
		EntityType:      "dispense_record",
		EntityID:        recID,
		Meaning:         esign.MeaningPerformedBy,
		Reason:          req.Reason,
		Payload:         signPayload,
		ReAuthConfirmed: req.ReAuthConfirmed,
		ReAuthProof:     req.ReAuthProof,
	})
	if err != nil {
		return DispenseRecord{}, err
	}

	var verifierID, verifierSigID string
	if requireFourEyes {
		verSig, err := s.esign.Cosign(ctx, *req.Verifier, esign.CosignRequest{
			ParentSignatureID: perfSig.ID,
			Meaning:           esign.MeaningVerifiedBy,
			Reason:            fmt.Sprintf("Контроль второго лица («четыре глаза») навески %s для серии %s", block.Code, req.BatchNumber),
			ReAuthConfirmed:   req.VerifierReAuthConfirmed,
			ReAuthProof:       req.VerifierReAuthProof,
		})
		if err != nil {
			return DispenseRecord{}, err
		}
		verifierID = req.Verifier.ID
		verifierSigID = verSig.ID
	}

	// 7. Списание сырья в прослеживаемость (Genealogy).
	mv, err := s.inv.RecordMovement(ctx, performer, inventory.MovementRequest{
		Type:        inventory.MoveIssueToBatch,
		HUID:        hu.ID,
		BatchNumber: req.BatchNumber,
		QuantityMg:  reading.NetMg,
		Reason:      fmt.Sprintf("Отвес по шагу %s рецептуры %s v%s", block.Code, rec.Code, rec.VersionString()),
	})
	if err != nil {
		return DispenseRecord{}, err
	}

	weighedAt := reading.Timestamp.UTC()
	if weighedAt.IsZero() {
		weighedAt = now
	}
	grossMg := reading.GrossMg
	if grossMg < reading.NetMg {
		grossMg = reading.NetMg + reading.TareMg
	}
	unit := reading.Unit
	if unit == "" {
		unit = "g"
	}

	record := DispenseRecord{
		ID:                   recID,
		BatchID:              strings.TrimSpace(req.BatchID),
		BatchNumber:          req.BatchNumber,
		RecipeID:             rec.ID,
		StepCode:             block.Code,
		MaterialCode:         hu.MaterialCode,
		LotID:                lot.ID,
		InternalLot:          lot.InternalLot,
		HUID:                 hu.ID,
		HUCode:               hu.HUCode,
		ScaleID:              req.ScaleID,
		TargetActiveMg:       targetActiveMg,
		CompensatedTargetMg:  compensatedMg,
		MinMg:                minMg,
		MaxMg:                maxMg,
		NetMg:                reading.NetMg,
		TareMg:               reading.TareMg,
		GrossMg:              grossMg,
		Unit:                 unit,
		Stable:               reading.Stable,
		RawFrame:             reading.RawFrame,
		InventoryMovementSeq: mv.Seq,
		PerformerID:          performer.ID,
		PerformerSignatureID: perfSig.ID,
		VerifierID:           verifierID,
		VerifierSignatureID:  verifierSigID,
		WeighedAt:            weighedAt,
	}

	// 8. Генерация и печать этикетки ZPL.
	record.ZPLLabel = BuildDispenseZPL(record)
	jobID := "LBL-" + record.ID[:8]
	receipt, err := s.printer.PrintZPL(ctx, req.PrinterID, jobID, record.ZPLLabel)
	if err != nil {
		s.auditRejection(ctx, performer, req.PrinterID, "WEIGH_DISPENSE_PRINT_ERROR", err.Error())
		return DispenseRecord{}, err
	}
	record.LabelJobID = receipt.JobID

	// 9. Регистрация в журнале аудита ALCOA+ и сохранение неизменяемой записи.
	auditRec, err := s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  performer.ID,
		ActorLogin: performer.Login,
		ActorRole:  string(performer.PrimaryRole()),
		TerminalID: performer.TerminalID,
		ClientIP:   performer.ClientIP,
		Action:     "WEIGH_DISPENSE_COMPLETED",
		EntityType: "dispense_record",
		EntityID:   record.ID,
		NewValue:   record,
		Reason:     req.Reason,
	})
	if err != nil {
		return DispenseRecord{}, err
	}
	record.AuditRecordID = auditRec.Seq

	s.mu.Lock()
	if s.store != nil {
		if err := s.store.AppendDispenseRecord(ctx, record); err != nil {
			s.mu.Unlock()
			return DispenseRecord{}, fmt.Errorf("сохранение записи взвешивания: %w", err)
		}
	}
	s.records = append(s.records, record)
	s.mu.Unlock()

	return record, nil
}

// ListRecords возвращает записи дозирования (при непустом batchNumber — только по указанной серии).
func (s *Service) ListRecords(_ context.Context, batchNumber string) []DispenseRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	batchNumber = strings.TrimSpace(batchNumber)
	out := make([]DispenseRecord, 0, len(s.records))
	for _, r := range s.records {
		if batchNumber != "" && r.BatchNumber != batchNumber {
			continue
		}
		out = append(out, r)
	}
	return out
}

// HasDispenseForStep проверяет наличие выполненной навески по указанной серии и коду шага.
func (s *Service) HasDispenseForStep(_ context.Context, batchNumber, stepCode string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.records {
		if r.BatchNumber == batchNumber && r.StepCode == stepCode {
			return true
		}
	}
	return false
}

// BuildDispenseZPL формирует этикетку ZPL для отвешенного тарного места.
func BuildDispenseZPL(rec DispenseRecord) string {
	return fmt.Sprintf(
		"^XA\n^CF0,28\n^FO40,30^FDMES PHARMA DISPENSE LABEL^FS\n"+
			"^FO40,70^FDBATCH: %s^FS\n"+
			"^FO40,105^FDMATERIAL: %s^FS\n"+
			"^FO40,140^FDLOT: %s  HU: %s^FS\n"+
			"^FO40,175^FDNET: %d mg (%.3f g)  TARE: %d mg^FS\n"+
			"^FO40,210^FDSCALE: %s  STEP: %s^FS\n"+
			"^FO40,245^FDDATE: %s^FS\n^XZ\n",
		rec.BatchNumber,
		rec.MaterialCode,
		rec.InternalLot,
		rec.HUCode,
		rec.NetMg,
		float64(rec.NetMg)/1000.0,
		rec.TareMg,
		rec.ScaleID,
		rec.StepCode,
		rec.WeighedAt.UTC().Format(time.RFC3339),
	)
}

func computeTargetAndBounds(block recipes.BuildingBlock, lot inventory.MaterialLot) (int64, int64, int64, error) {
	if block.Tolerance.NominalMg <= 0 {
		return 0, 0, 0, ErrInvalidInput
	}
	if block.PotencyAdjusted {
		basis := block.PotencyBasis
		if basis == "" {
			basis = "ANHYDROUS"
		}
		res, err := recipes.CalculatePotencyCompensatedMass(recipes.PotencyInput{
			TargetActiveMg:  block.Tolerance.NominalMg,
			AssayPercent:    lot.CoA.AssayPercent,
			MoisturePercent: lot.CoA.MoisturePercent,
			PotencyBasis:    basis,
			TolerancePct:    block.Tolerance.TolerancePct,
			ToleranceAbsMg:  block.Tolerance.ToleranceAbsMg,
		})
		if err != nil {
			return 0, 0, 0, err
		}
		return res.CompensatedMassMg, res.MinMassMg, res.MaxMassMg, nil
	}

	nominal := block.Tolerance.NominalMg
	tol := block.Tolerance.ToleranceAbsMg
	if tol <= 0 && block.Tolerance.TolerancePct > 0 {
		tol = int64(math.Round(float64(nominal) * block.Tolerance.TolerancePct / 100.0))
	}
	minMg := nominal - tol
	if minMg < 1 {
		minMg = 1
	}
	maxMg := nominal + tol
	return nominal, minMg, maxMg, nil
}

func (s *Service) auditRejection(ctx context.Context, principal auth.Principal, entityID, action, reason string) {
	_, _ = s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     action,
		EntityType: "dispense_record",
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
