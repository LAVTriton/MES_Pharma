// Пакет reports реализует модуль регламентной отчётности GMP:
// сводное неизменяемое досье серии eBR с SHA-256 и криптоподписью,
// печатный HTML-документ (html/template с защитой от XSS),
// отчёты прослеживаемости (Genealogy), отклонений/CAPA и верифицированный экспорт audit_trail.
package reports

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/ebr"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/weighdispense"
)

// Типовые ошибки модуля регламентной отчётности.
var (
	ErrNotFound     = errors.New("регламентный отчёт или сущность не найдены")
	ErrInvalidInput = errors.New("некорректные параметры формирования отчёта")
)

// BatchDossierPayload — содержательная часть сводного досье серии eBR, защищаемая SHA-256 и криптоподписью.
type BatchDossierPayload struct {
	Batch            ebr.BatchOrder                 `json:"batch"`
	Recipe           recipes.MasterRecipe           `json:"recipe"`
	PrimaryEquipment equipment.Equipment            `json:"primary_equipment"`
	EquipmentLogbook []equipment.LogEntry           `json:"equipment_logbook"`
	DispenseRecords  []weighdispense.DispenseRecord `json:"dispense_records"`
	StepRecords      []ebr.StepRecord               `json:"step_records"`
	Deviations       []ebr.Deviation                `json:"deviations"`
	RBESummary       ebr.RBEReport                  `json:"rbe_summary"`
	ReleaseDecision  *ebr.BatchRelease              `json:"release_decision,omitempty"`
	Signatures       []esign.SignatureRecord        `json:"signatures"`
}

// BatchDossier — неизменяемый подписанный документ сводного досье серии eBR.
type BatchDossier struct {
	ID               string              `json:"id"`
	ReportType       string              `json:"report_type"`
	BatchID          string              `json:"batch_id"`
	BatchNumber      string              `json:"batch_number"`
	Payload          BatchDossierPayload `json:"payload"`
	PayloadSHA256    string              `json:"payload_sha256"`
	SignatureB64     string              `json:"signature_b64"`
	CryptoAlgorithm  string              `json:"crypto_algorithm"`
	CryptoKeyVersion string              `json:"crypto_key_version"`
	GeneratedBy      string              `json:"generated_by"`
	AuditRecordID    int64               `json:"audit_record_id"`
	GeneratedAt      time.Time           `json:"generated_at"`
}

// GenealogyGMPReport — подписанный отчёт прямой и обратной прослеживаемости сырья и тарных мест.
type GenealogyGMPReport struct {
	ID               string                    `json:"id"`
	ReportType       string                    `json:"report_type"`
	Genealogy        inventory.GenealogyReport `json:"genealogy"`
	PayloadSHA256    string                    `json:"payload_sha256"`
	SignatureB64     string                    `json:"signature_b64"`
	CryptoAlgorithm  string                    `json:"crypto_algorithm"`
	CryptoKeyVersion string                    `json:"crypto_key_version"`
	GeneratedBy      string                    `json:"generated_by"`
	AuditRecordID    int64                     `json:"audit_record_id"`
	GeneratedAt      time.Time                 `json:"generated_at"`
}

// DeviationGMPReport — подписанный сводный реестр отклонений, CAPA и блокировок.
type DeviationGMPReport struct {
	ID                     string          `json:"id"`
	ReportType             string          `json:"report_type"`
	BatchID                string          `json:"batch_id,omitempty"`
	TotalDeviations        int             `json:"total_deviations"`
	OpenDeviations         int             `json:"open_deviations"`
	ClosedDeviations       int             `json:"closed_deviations"`
	OpenBlockingDeviations int             `json:"open_blocking_deviations"`
	BySeverity             map[string]int  `json:"by_severity"`
	Items                  []ebr.Deviation `json:"items"`
	PayloadSHA256          string          `json:"payload_sha256"`
	SignatureB64           string          `json:"signature_b64"`
	CryptoAlgorithm        string          `json:"crypto_algorithm"`
	CryptoKeyVersion       string          `json:"crypto_key_version"`
	GeneratedBy            string          `json:"generated_by"`
	AuditRecordID          int64           `json:"audit_record_id"`
	GeneratedAt            time.Time       `json:"generated_at"`
}

// AuditExportReport — верифицированный подписанный экспорт журнала audit_trail.
type AuditExportReport struct {
	ID               string                   `json:"id"`
	ReportType       string                   `json:"report_type"`
	Verification     audit.VerificationReport `json:"verification"`
	Total            int                      `json:"total"`
	Items            []audit.AuditRecord      `json:"items"`
	PayloadSHA256    string                   `json:"payload_sha256"`
	SignatureB64     string                   `json:"signature_b64"`
	CryptoAlgorithm  string                   `json:"crypto_algorithm"`
	CryptoKeyVersion string                   `json:"crypto_key_version"`
	GeneratedBy      string                   `json:"generated_by"`
	AuditRecordID    int64                    `json:"audit_record_id"`
	GeneratedAt      time.Time                `json:"generated_at"`
}

// Service формирует и архивирует подписанные регламентные отчёты GMP.
type Service struct {
	crypto    crypto.Provider
	audit     *audit.Service
	esign     *esign.Service
	equipment *equipment.Service
	recipes   *recipes.Service
	inventory *inventory.Service
	wd        *weighdispense.Service
	ebr       *ebr.Service

	mu       sync.RWMutex
	dossiers map[string]BatchDossier
	order    []string
	store    Store
}

// NewService создаёт сервис регламентной отчётности GMP.
func NewService(
	provider crypto.Provider,
	auditSvc *audit.Service,
	esignSvc *esign.Service,
	eqSvc *equipment.Service,
	recSvc *recipes.Service,
	invSvc *inventory.Service,
	wdSvc *weighdispense.Service,
	ebrSvc *ebr.Service,
) (*Service, error) {
	if provider == nil || auditSvc == nil || esignSvc == nil || eqSvc == nil || recSvc == nil || invSvc == nil || wdSvc == nil || ebrSvc == nil {
		return nil, errors.New("все зависимости модуля reports обязательны")
	}
	return &Service{
		crypto:    provider,
		audit:     auditSvc,
		esign:     esignSvc,
		equipment: eqSvc,
		recipes:   recSvc,
		inventory: invSvc,
		wd:        wdSvc,
		ebr:       ebrSvc,
		dossiers:  make(map[string]BatchDossier),
	}, nil
}

// GenerateBatchDossier формирует неизменяемое криптографически подписанное сводное досье серии eBR.
func (s *Service) GenerateBatchDossier(ctx context.Context, principal auth.Principal, batchID string) (BatchDossier, error) {
	batchID = strings.TrimSpace(batchID)
	if batchID == "" {
		return BatchDossier{}, fmt.Errorf("%w: batch_id обязателен", ErrInvalidInput)
	}
	batch, err := s.ebr.GetBatch(ctx, batchID)
	if err != nil {
		return BatchDossier{}, fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	recipe, err := s.recipes.Get(ctx, batch.RecipeID)
	if err != nil {
		return BatchDossier{}, fmt.Errorf("%w: рецептура %s: %w", ErrNotFound, batch.RecipeID, err)
	}
	eq, err := s.equipment.GetEquipment(ctx, batch.PrimaryEquipmentID)
	if err != nil {
		return BatchDossier{}, fmt.Errorf("%w: оборудование %s: %w", ErrNotFound, batch.PrimaryEquipmentID, err)
	}
	rbe, err := s.ebr.GetRBEReport(ctx, batch.ID)
	if err != nil {
		return BatchDossier{}, err
	}

	var releasePtr *ebr.BatchRelease
	if rel, ok := s.ebr.GetRelease(ctx, batch.ID); ok {
		relCopy := rel
		releasePtr = &relCopy
	}

	// Сбор электронных подписей 21 CFR Part 11 по всем идентификаторам, связанным с серией.
	sigIDs := make([]string, 0, len(rbe.SignatureIDs)+2)
	sigIDs = append(sigIDs, rbe.SignatureIDs...)
	if releasePtr != nil && releasePtr.QASignatureID != "" {
		sigIDs = append(sigIDs, releasePtr.QASignatureID)
	}
	seenSig := make(map[string]struct{}, len(sigIDs))
	sigs := make([]esign.SignatureRecord, 0, len(sigIDs))
	for _, id := range sigIDs {
		if id == "" {
			continue
		}
		if _, dup := seenSig[id]; dup {
			continue
		}
		seenSig[id] = struct{}{}
		if rec, ok := s.esign.GetByID(ctx, id); ok {
			sigs = append(sigs, rec)
		}
	}

	payload := BatchDossierPayload{
		Batch:            batch,
		Recipe:           recipe,
		PrimaryEquipment: eq,
		EquipmentLogbook: s.equipment.ListLogbook(ctx, eq.ID),
		DispenseRecords:  s.wd.ListRecords(ctx, batch.BatchNumber),
		StepRecords:      rbe.StepRecords,
		Deviations:       rbe.Deviations,
		RBESummary:       rbe,
		ReleaseDecision:  releasePtr,
		Signatures:       sigs,
	}

	shaHex, sigB64, err := s.signPayload(ctx, payload)
	if err != nil {
		return BatchDossier{}, err
	}

	id, err := newUUIDv4()
	if err != nil {
		return BatchDossier{}, err
	}

	auditRec, err := s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     "REPORT_BATCH_DOSSIER_GENERATED",
		EntityType: "GMP_REPORT",
		EntityID:   id,
		Reason:     fmt.Sprintf("сформировано досье eBR серии %s (SHA-256: %s)", batch.BatchNumber, shaHex),
	})
	if err != nil {
		return BatchDossier{}, err
	}

	dossier := BatchDossier{
		ID:               id,
		ReportType:       "BATCH_DOSSIER",
		BatchID:          batch.ID,
		BatchNumber:      batch.BatchNumber,
		Payload:          payload,
		PayloadSHA256:    shaHex,
		SignatureB64:     sigB64,
		CryptoAlgorithm:  s.crypto.Algorithm(),
		CryptoKeyVersion: s.crypto.KeyVersion(),
		GeneratedBy:      principal.Login,
		AuditRecordID:    auditRec.Seq,
		GeneratedAt:      time.Now().UTC(),
	}

	payloadRaw, mErr := json.Marshal(dossier.Payload)
	s.mu.Lock()
	if s.store != nil && mErr == nil {
		if err := s.store.AppendGMPReport(ctx, GMPReportRecord{
			ID:               dossier.ID,
			ReportType:       dossier.ReportType,
			BatchID:          dossier.BatchID,
			BatchNumber:      dossier.BatchNumber,
			PayloadJSON:      payloadRaw,
			PayloadSHA256:    dossier.PayloadSHA256,
			SignatureB64:     dossier.SignatureB64,
			CryptoAlgorithm:  dossier.CryptoAlgorithm,
			CryptoKeyVersion: dossier.CryptoKeyVersion,
			GeneratedBy:      dossier.GeneratedBy,
			AuditRecordID:    dossier.AuditRecordID,
			GeneratedAt:      dossier.GeneratedAt,
		}); err != nil {
			s.mu.Unlock()
			return BatchDossier{}, fmt.Errorf("сохранение досье серии в gmp_reports: %w", err)
		}
	}
	s.dossiers[id] = dossier
	s.order = append(s.order, id)
	s.mu.Unlock()

	return cloneDossier(dossier), nil
}

// GetBatchDossier возвращает неизменяемую копию ранее сформированного досье eBR.
func (s *Service) GetBatchDossier(_ context.Context, id string) (BatchDossier, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.dossiers[strings.TrimSpace(id)]
	if !ok {
		return BatchDossier{}, ErrNotFound
	}
	return cloneDossier(d), nil
}

// ListBatchDossiers возвращает список сформированных досье eBR (опционально с фильтром по batch_id).
func (s *Service) ListBatchDossiers(_ context.Context, batchID string) []BatchDossier {
	s.mu.RLock()
	defer s.mu.RUnlock()
	filter := strings.TrimSpace(batchID)
	out := make([]BatchDossier, 0, len(s.order))
	for _, id := range s.order {
		d := s.dossiers[id]
		if filter != "" && d.BatchID != filter {
			continue
		}
		out = append(out, cloneDossier(d))
	}
	return out
}

// VerifyBatchDossier проверяет целостность SHA-256 и криптографическую подпись досье eBR.
func (s *Service) VerifyBatchDossier(ctx context.Context, dossier BatchDossier) (bool, error) {
	raw, err := json.Marshal(dossier.Payload)
	if err != nil {
		return false, err
	}
	computedHash := s.crypto.HashSHA256(raw)
	if computedHash != dossier.PayloadSHA256 {
		return false, nil
	}
	sigBytes, err := base64.StdEncoding.DecodeString(dossier.SignatureB64)
	if err != nil {
		return false, err
	}
	if err := s.crypto.Verify(ctx, raw, sigBytes); err != nil {
		return false, nil
	}
	return true, nil
}

// GenerateGenealogyReport формирует подписанный отчёт прямой и обратной прослеживаемости.
func (s *Service) GenerateGenealogyReport(ctx context.Context, principal auth.Principal, batchNumber, lotID, huID string) (GenealogyGMPReport, error) {
	gen, err := s.inventory.GetGenealogy(ctx, batchNumber, lotID, huID)
	if err != nil {
		return GenealogyGMPReport{}, err
	}
	shaHex, sigB64, err := s.signPayload(ctx, gen)
	if err != nil {
		return GenealogyGMPReport{}, err
	}
	id, err := newUUIDv4()
	if err != nil {
		return GenealogyGMPReport{}, err
	}
	auditRec, err := s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     "REPORT_GENEALOGY_GENERATED",
		EntityType: "GMP_REPORT",
		EntityID:   id,
		Reason:     fmt.Sprintf("отчёт прослеживаемости (batch=%s, lot=%s, hu=%s)", batchNumber, lotID, huID),
	})
	if err != nil {
		return GenealogyGMPReport{}, err
	}
	return GenealogyGMPReport{
		ID:               id,
		ReportType:       "GENEALOGY",
		Genealogy:        gen,
		PayloadSHA256:    shaHex,
		SignatureB64:     sigB64,
		CryptoAlgorithm:  s.crypto.Algorithm(),
		CryptoKeyVersion: s.crypto.KeyVersion(),
		GeneratedBy:      principal.Login,
		AuditRecordID:    auditRec.Seq,
		GeneratedAt:      time.Now().UTC(),
	}, nil
}

// GenerateDeviationReport формирует подписанный сводный реестр отклонений, CAPA и блокировок.
func (s *Service) GenerateDeviationReport(ctx context.Context, principal auth.Principal, batchID string) (DeviationGMPReport, error) {
	items := s.ebr.ListDeviations(ctx, strings.TrimSpace(batchID), "")
	bySev := map[string]int{"MINOR": 0, "MAJOR": 0, "CRITICAL": 0}
	var openCnt, closedCnt, blockingCnt int
	for _, d := range items {
		bySev[string(d.Severity)]++
		if d.Status == ebr.DeviationOpen {
			openCnt++
			if d.Severity == ebr.SeverityMajor || d.Severity == ebr.SeverityCritical {
				blockingCnt++
			}
		} else {
			closedCnt++
		}
	}
	payload := struct {
		BatchID                string          `json:"batch_id,omitempty"`
		TotalDeviations        int             `json:"total_deviations"`
		OpenDeviations         int             `json:"open_deviations"`
		ClosedDeviations       int             `json:"closed_deviations"`
		OpenBlockingDeviations int             `json:"open_blocking_deviations"`
		BySeverity             map[string]int  `json:"by_severity"`
		Items                  []ebr.Deviation `json:"items"`
	}{
		BatchID:                strings.TrimSpace(batchID),
		TotalDeviations:        len(items),
		OpenDeviations:         openCnt,
		ClosedDeviations:       closedCnt,
		OpenBlockingDeviations: blockingCnt,
		BySeverity:             bySev,
		Items:                  items,
	}
	shaHex, sigB64, err := s.signPayload(ctx, payload)
	if err != nil {
		return DeviationGMPReport{}, err
	}
	id, err := newUUIDv4()
	if err != nil {
		return DeviationGMPReport{}, err
	}
	auditRec, err := s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     "REPORT_DEVIATIONS_GENERATED",
		EntityType: "GMP_REPORT",
		EntityID:   id,
		Reason:     fmt.Sprintf("сводный реестр отклонений (всего=%d, открыто=%d)", len(items), openCnt),
	})
	if err != nil {
		return DeviationGMPReport{}, err
	}
	return DeviationGMPReport{
		ID:                     id,
		ReportType:             "DEVIATIONS",
		BatchID:                payload.BatchID,
		TotalDeviations:        len(items),
		OpenDeviations:         openCnt,
		ClosedDeviations:       closedCnt,
		OpenBlockingDeviations: blockingCnt,
		BySeverity:             bySev,
		Items:                  items,
		PayloadSHA256:          shaHex,
		SignatureB64:           sigB64,
		CryptoAlgorithm:        s.crypto.Algorithm(),
		CryptoKeyVersion:       s.crypto.KeyVersion(),
		GeneratedBy:            principal.Login,
		AuditRecordID:          auditRec.Seq,
		GeneratedAt:            time.Now().UTC(),
	}, nil
}

// ExportAuditReport формирует верифицированный подписанный экспорт audit_trail с результатом VerifyChain().
func (s *Service) ExportAuditReport(ctx context.Context, principal auth.Principal, filter audit.Filter) (AuditExportReport, error) {
	if filter.Limit <= 0 {
		filter.Limit = 500
	}
	items, total, err := s.audit.List(ctx, filter)
	if err != nil {
		return AuditExportReport{}, err
	}
	verification, err := s.audit.VerifyChain(ctx)
	if err != nil {
		return AuditExportReport{}, err
	}
	payload := struct {
		Verification audit.VerificationReport `json:"verification"`
		Total        int                      `json:"total"`
		Items        []audit.AuditRecord      `json:"items"`
	}{
		Verification: verification,
		Total:        total,
		Items:        items,
	}
	shaHex, sigB64, err := s.signPayload(ctx, payload)
	if err != nil {
		return AuditExportReport{}, err
	}
	id, err := newUUIDv4()
	if err != nil {
		return AuditExportReport{}, err
	}
	auditRec, err := s.audit.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		Action:     "REPORT_AUDIT_EXPORT_GENERATED",
		EntityType: "GMP_REPORT",
		EntityID:   id,
		Reason:     fmt.Sprintf("верифицированный экспорт audit_trail (записей=%d, valid=%t)", total, verification.Valid),
	})
	if err != nil {
		return AuditExportReport{}, err
	}
	return AuditExportReport{
		ID:               id,
		ReportType:       "AUDIT_EXPORT",
		Verification:     verification,
		Total:            total,
		Items:            items,
		PayloadSHA256:    shaHex,
		SignatureB64:     sigB64,
		CryptoAlgorithm:  s.crypto.Algorithm(),
		CryptoKeyVersion: s.crypto.KeyVersion(),
		GeneratedBy:      principal.Login,
		AuditRecordID:    auditRec.Seq,
		GeneratedAt:      time.Now().UTC(),
	}, nil
}

func (s *Service) signPayload(ctx context.Context, payload any) (string, string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", "", err
	}
	shaHex := s.crypto.HashSHA256(raw)
	sig, err := s.crypto.Sign(ctx, raw)
	if err != nil {
		return "", "", err
	}
	return shaHex, base64.StdEncoding.EncodeToString(sig), nil
}

func cloneDossier(d BatchDossier) BatchDossier {
	raw, err := json.Marshal(d)
	if err != nil {
		return d
	}
	var out BatchDossier
	if err := json.Unmarshal(raw, &out); err != nil {
		return d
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

var dossierHTMLTemplate = template.Must(template.New("dossier").Parse(`<!DOCTYPE html>
<html lang="ru">
<head>
  <meta charset="utf-8" />
  <title>Сводное досье серии eBR {{.BatchNumber}}</title>
  <style>
    body { font-family: Arial, sans-serif; color: #111827; margin: 24px; line-height: 1.45; }
    h1, h2 { color: #0f172a; border-bottom: 1px solid #cbd5e1; padding-bottom: 4px; }
    table { width: 100%; border-collapse: collapse; margin: 12px 0 20px; font-size: 13px; }
    th, td { border: 1px solid #cbd5e1; padding: 6px 8px; text-align: left; }
    th { background: #f1f5f9; }
    .meta { background: #f8fafc; border: 1px solid #cbd5e1; padding: 12px; margin-bottom: 16px; }
    .crypto { background: #ecfdf5; border: 1px solid #10b981; padding: 12px; font-family: monospace; font-size: 12px; word-break: break-all; }
  </style>
</head>
<body>
  <h1>Сводное досье производственной серии eBR (GMP / 21 CFR Part 11)</h1>
  <div class="meta">
    <div><strong>Идентификатор документа:</strong> {{.ID}}</div>
    <div><strong>Номер серии:</strong> {{.BatchNumber}} (статус: {{.Payload.Batch.Status}})</div>
    <div><strong>Препарат:</strong> {{.Payload.Batch.ProductName}} ({{.Payload.Batch.ProductCode}})</div>
    <div><strong>Мастер-рецептура MBR:</strong> {{.Payload.Recipe.Code}} v{{.Payload.Recipe.VersionMajor}}.{{.Payload.Recipe.VersionMinor}} ({{.Payload.Recipe.Status}})</div>
    <div><strong>Основное производственное оборудование:</strong> {{.Payload.PrimaryEquipment.Code}} — {{.Payload.PrimaryEquipment.Name}} ({{.Payload.PrimaryEquipment.Status}})</div>
    <div><strong>Сформировал:</strong> {{.GeneratedBy}} | <strong>Дата формирования (UTC):</strong> {{.GeneratedAt.Format "2006-01-02 15:04:05 UTC"}}</div>
  </div>

  <h2>1. Протокол взвешивания и дозирования (Weigh &amp; Dispense)</h2>
  <table>
    <thead><tr><th>Шаг</th><th>Сырьё</th><th>Партия / HU</th><th>Целевая (с компенсацией), мг</th><th>Факт нетто, мг</th><th>Допуск, мг</th><th>Оператор</th></tr></thead>
    <tbody>
    {{range .Payload.DispenseRecords}}
      <tr><td>{{.StepCode}}</td><td>{{.MaterialCode}}</td><td>{{.InternalLot}} / {{.HUCode}}</td><td>{{.CompensatedTargetMg}}</td><td>{{.NetMg}}</td><td>[{{.MinMg}}..{{.MaxMg}}]</td><td>{{.PerformerID}}</td></tr>
    {{else}}
      <tr><td colspan="7">Записи взвешивания отсутствуют</td></tr>
    {{end}}
    </tbody>
  </table>

  <h2>2. Выполнение шагов eBR и контроль IPC</h2>
  <table>
    <thead><tr><th>№</th><th>Код шага</th><th>Наименование</th><th>IPC</th><th>Исполнитель</th><th>Дата (UTC)</th></tr></thead>
    <tbody>
    {{range .Payload.StepRecords}}
      <tr><td>{{.Sequence}}</td><td>{{.StepCode}}</td><td>{{.Title}}</td><td>{{if .IPCPassed}}ПРОЙДЕН{{else}}ОТКЛОНЕНИЕ{{end}}</td><td>{{.PerformerID}}</td><td>{{.ExecutedAt.Format "2006-01-02 15:04:05"}}</td></tr>
    {{else}}
      <tr><td colspan="6">Шаги eBR не выполнялись</td></tr>
    {{end}}
    </tbody>
  </table>

  <h2>3. Отклонения и корректирующие действия (CAPA)</h2>
  <table>
    <thead><tr><th>Номер</th><th>Критичность</th><th>Статус</th><th>Описание</th><th>Обоснование CAPA</th><th>Закрыл (QA)</th></tr></thead>
    <tbody>
    {{range .Payload.Deviations}}
      <tr><td>{{.DeviationNumber}}</td><td>{{.Severity}}</td><td>{{.Status}}</td><td>{{.Description}}</td><td>{{.CAPAJustification}}</td><td>{{.ResolvedBy}}</td></tr>
    {{else}}
      <tr><td colspan="6">Отклонения не зарегистрированы</td></tr>
    {{end}}
    </tbody>
  </table>

  <h2>4. Сводка Review by Exception (RBE) и решение QA</h2>
  <div class="meta">
    <div><strong>Выполнено шагов:</strong> {{.Payload.RBESummary.CompletedSteps}} / {{.Payload.RBESummary.TotalSteps}}</div>
    <div><strong>Открытых блокирующих отклонений:</strong> {{.Payload.RBESummary.OpenBlockingDeviations}}</div>
    <div><strong>Готовность к выпуску:</strong> {{if .Payload.RBESummary.ReadyForRelease}}ДА{{else}}НЕТ{{end}}</div>
    {{if .Payload.ReleaseDecision}}
    <div><strong>Решение QA:</strong> {{.Payload.ReleaseDecision.Decision}} ({{.Payload.ReleaseDecision.QAActorID}}, основание: {{.Payload.ReleaseDecision.Reason}})</div>
    {{else}}
    <div><strong>Решение QA:</strong> не принято</div>
    {{end}}
  </div>

  <h2>5. Электронные подписи (21 CFR Part 11)</h2>
  <table>
    <thead><tr><th>ID подписи</th><th>Смысл</th><th>Подписант</th><th>Роль</th><th>Причина</th><th>Дата (UTC)</th></tr></thead>
    <tbody>
    {{range .Payload.Signatures}}
      <tr><td>{{.ID}}</td><td>{{.Meaning}}</td><td>{{.SignerFullName}}</td><td>{{.SignerRole}}</td><td>{{.Reason}}</td><td>{{.SignedAtUTC.Format "2006-01-02 15:04:05"}}</td></tr>
    {{else}}
      <tr><td colspan="6">Электронные подписи не привязаны</td></tr>
    {{end}}
    </tbody>
  </table>

  <h2>6. Криптографическая целостность документа</h2>
  <div class="crypto">
    <div><strong>Алгоритм:</strong> {{.CryptoAlgorithm}} (ключ {{.CryptoKeyVersion}})</div>
    <div><strong>SHA-256 содержимого:</strong> {{.PayloadSHA256}}</div>
    <div><strong>Цифровая подпись (Base64):</strong> {{.SignatureB64}}</div>
    <div><strong>Запись в Audit Trail:</strong> #{{.AuditRecordID}}</div>
  </div>
</body>
</html>
`))

// WriteDossierHTML записывает безопасный печатный HTML-документ досье серии eBR напрямую в io.Writer через html/template.
func WriteDossierHTML(w io.Writer, dossier BatchDossier) error {
	return dossierHTMLTemplate.Execute(w, dossier)
}

// RenderDossierHTML формирует безопасный печатный HTML-документ досье серии eBR с экранированием XSS.
func RenderDossierHTML(dossier BatchDossier) ([]byte, error) {
	var buf bytes.Buffer
	if err := WriteDossierHTML(&buf, dossier); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
