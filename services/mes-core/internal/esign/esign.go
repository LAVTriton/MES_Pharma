// Пакет esign реализует электронные подписи по FDA 21 CFR Part 11
// с обязательной повторной аутентификацией и жёстким контролем правила «четыре глаза».
package esign

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
)

// Meaning — нормативное значение электронной подписи (21 CFR Part 11 §11.50).
type Meaning string

const (
	MeaningPerformedBy Meaning = "PERFORMED_BY"
	MeaningVerifiedBy  Meaning = "VERIFIED_BY"
	MeaningApprovedBy  Meaning = "APPROVED_BY"
	MeaningReleasedBy  Meaning = "RELEASED_BY"
)

// IsValid проверяет допустимость значения электронной подписи.
func (m Meaning) IsValid() bool {
	switch m {
	case MeaningPerformedBy, MeaningVerifiedBy, MeaningApprovedBy, MeaningReleasedBy:
		return true
	default:
		return false
	}
}

var (
	// ErrInvalidRequest возвращается при отсутствии обязательных реквизитов подписи.
	ErrInvalidRequest = errors.New("некорректные реквизиты электронной подписи")
	// ErrReAuthRequired возвращается при отсутствии или истечении окна повторной аутентификации.
	ErrReAuthRequired = errors.New("требуется повторная аутентификация подписанта (21 CFR Part 11)")
	// ErrFourEyesViolation возвращается при попытке выполнить вторую подпись тем же пользователем.
	ErrFourEyesViolation = errors.New("нарушение правила «четыре глаза»: вторая подпись должна выполняться другим сотрудником")
	// ErrInsufficientCosignRole возвращается, если у контролёра нет роли supervisor или qa.
	ErrInsufficientCosignRole = errors.New("для второго подписания («четыре глаза») требуется роль supervisor или qa")
	// ErrParentSignatureNotFound возвращается, если родительская подпись не найдена.
	ErrParentSignatureNotFound = errors.New("исходная электронная подпись не найдена")
)

// SignatureRecord — зафиксированная неизменяемая электронная подпись.
type SignatureRecord struct {
	ID                string    `json:"id"`
	SignerID          string    `json:"signer_id"`
	SignerFullName    string    `json:"signer_full_name"`
	SignerRole        auth.Role `json:"signer_role"`
	Meaning           Meaning   `json:"meaning"`
	Reason            string    `json:"reason"`
	EntityType        string    `json:"entity_type"`
	EntityID          string    `json:"entity_id"`
	PayloadHash       string    `json:"payload_hash"`
	SignedAtUTC       time.Time `json:"signed_at_utc"`
	Signature         string    `json:"signature"`
	KeyVersion        string    `json:"key_version"`
	ParentSignatureID string    `json:"parent_signature_id,omitempty"`
	AuditRecordID     int64     `json:"audit_record_id"`
}

// SignRequest — запрос на первичное подписание объекта.
type SignRequest struct {
	EntityType      string  `json:"entity_type"`
	EntityID        string  `json:"entity_id"`
	Meaning         Meaning `json:"meaning"`
	Reason          string  `json:"reason"`
	Payload         string  `json:"payload,omitempty"`
	PayloadHash     string  `json:"payload_hash,omitempty"`
	ReAuthProof     string  `json:"reauth_proof,omitempty"`
	ReAuthConfirmed bool    `json:"reauth_confirmed,omitempty"`
}

// CosignRequest — запрос на второе подписание по правилу «четыре глаза».
type CosignRequest struct {
	ParentSignatureID string  `json:"parent_signature_id"`
	Meaning           Meaning `json:"meaning,omitempty"`
	Reason            string  `json:"reason"`
	ReAuthProof       string  `json:"reauth_proof,omitempty"`
	ReAuthConfirmed   bool    `json:"reauth_confirmed,omitempty"`
}

// ListFilter задаёт фильтры выборки электронных подписей.
type ListFilter struct {
	EntityType string
	EntityID   string
}

// Service управляет созданием, проверкой «четырёх глаз» и аудитом электронных подписей.
type Service struct {
	provider     crypto.Provider
	auditSvc     *audit.Service
	directory    auth.DirectoryAuthenticator
	reAuthMaxAge time.Duration
	now          func() time.Time

	mu      sync.RWMutex
	records []SignatureRecord
	byID    map[string]SignatureRecord
	store   Store
}

// NewService создаёт сервис электронных подписей 21 CFR Part 11.
func NewService(provider crypto.Provider, auditSvc *audit.Service, directory auth.DirectoryAuthenticator, reAuthMaxAge time.Duration) (*Service, error) {
	if provider == nil {
		return nil, errors.New("не задан криптопровайдер для сервиса электронных подписей")
	}
	if auditSvc == nil {
		return nil, errors.New("не задан сервис журнала аудита для электронных подписей")
	}
	if reAuthMaxAge <= 0 {
		reAuthMaxAge = 120 * time.Second
	}
	return &Service{
		provider:     provider,
		auditSvc:     auditSvc,
		directory:    directory,
		reAuthMaxAge: reAuthMaxAge,
		now:          func() time.Time { return time.Now().UTC() },
		byID:         make(map[string]SignatureRecord),
	}, nil
}

// Sign выполняет первичную электронную подпись с проверкой повторной аутентификации и записью в audit_trail.
func (s *Service) Sign(ctx context.Context, principal auth.Principal, req SignRequest) (SignatureRecord, error) {
	req.EntityType = strings.TrimSpace(req.EntityType)
	req.EntityID = strings.TrimSpace(req.EntityID)
	req.Reason = strings.TrimSpace(req.Reason)

	if req.EntityType == "" || req.EntityID == "" || req.Reason == "" || !req.Meaning.IsValid() {
		s.auditRejection(ctx, principal, req.EntityType, req.EntityID, "ESIGN_REJECTED", "не заполнены обязательные реквизиты подписи или meaning")
		return SignatureRecord{}, fmt.Errorf("%w: обязательны entity_type, entity_id, meaning и reason", ErrInvalidRequest)
	}

	if err := s.verifyReAuth(ctx, principal, req.ReAuthProof, req.ReAuthConfirmed); err != nil {
		s.auditRejection(ctx, principal, req.EntityType, req.EntityID, "ESIGN_REJECTED", err.Error())
		return SignatureRecord{}, err
	}

	payloadHash, err := s.resolvePayloadHash(req.Payload, req.PayloadHash)
	if err != nil {
		s.auditRejection(ctx, principal, req.EntityType, req.EntityID, "ESIGN_REJECTED", err.Error())
		return SignatureRecord{}, err
	}

	return s.persistSignature(ctx, principal, req.EntityType, req.EntityID, req.Meaning, req.Reason, payloadHash, "", "ESIGN_SIGNED")
}

// Cosign выполняет вторую электронную подпись с жёстким соблюдением правила «четыре глаза».
func (s *Service) Cosign(ctx context.Context, principal auth.Principal, req CosignRequest) (SignatureRecord, error) {
	req.ParentSignatureID = strings.TrimSpace(req.ParentSignatureID)
	req.Reason = strings.TrimSpace(req.Reason)

	if req.ParentSignatureID == "" || req.Reason == "" {
		return SignatureRecord{}, fmt.Errorf("%w: обязательны parent_signature_id и reason", ErrInvalidRequest)
	}

	s.mu.RLock()
	parent, exists := s.byID[req.ParentSignatureID]
	s.mu.RUnlock()
	if !exists {
		return SignatureRecord{}, ErrParentSignatureNotFound
	}

	// Жёсткая проверка правила «четыре глаза»: контролёр обязан быть другим пользователем.
	if principal.ID == "" || principal.ID == parent.SignerID {
		s.auditRejection(ctx, principal, parent.EntityType, parent.EntityID, "ESIGN_COSIGN_REJECTED",
			fmt.Sprintf("нарушение правила «четыре глаза»: попытка повторного подписания записи %s тем же пользователем (%s)", parent.ID, principal.Login))
		return SignatureRecord{}, ErrFourEyesViolation
	}

	// Контролёр обязан обладать ролью supervisor или qa.
	if !auth.HasAnyRole(principal.Roles, auth.RoleSupervisor, auth.RoleQA) {
		s.auditRejection(ctx, principal, parent.EntityType, parent.EntityID, "ESIGN_COSIGN_REJECTED",
			fmt.Sprintf("недостаточная роль для второго подписания записи %s (текущая роль: %s)", parent.ID, principal.PrimaryRole()))
		return SignatureRecord{}, ErrInsufficientCosignRole
	}

	meaning := req.Meaning
	if meaning == "" {
		meaning = MeaningVerifiedBy
	}
	if meaning == MeaningPerformedBy || !meaning.IsValid() {
		s.auditRejection(ctx, principal, parent.EntityType, parent.EntityID, "ESIGN_COSIGN_REJECTED",
			"недопустимое значение meaning для второй подписи")
		return SignatureRecord{}, fmt.Errorf("%w: для второй подписи допустимы VERIFIED_BY, APPROVED_BY или RELEASED_BY", ErrInvalidRequest)
	}

	if err := s.verifyReAuth(ctx, principal, req.ReAuthProof, req.ReAuthConfirmed); err != nil {
		s.auditRejection(ctx, principal, parent.EntityType, parent.EntityID, "ESIGN_COSIGN_REJECTED", err.Error())
		return SignatureRecord{}, err
	}

	return s.persistSignature(ctx, principal, parent.EntityType, parent.EntityID, meaning, req.Reason, parent.PayloadHash, parent.ID, "ESIGN_COSIGNED")
}

// List возвращает электронные подписи в обратном хронологическом порядке.
func (s *Service) List(ctx context.Context, filter ListFilter) ([]SignatureRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]SignatureRecord, 0, len(s.records))
	for i := len(s.records) - 1; i >= 0; i-- {
		rec := s.records[i]
		if filter.EntityType != "" && !strings.EqualFold(rec.EntityType, filter.EntityType) {
			continue
		}
		if filter.EntityID != "" && !strings.EqualFold(rec.EntityID, filter.EntityID) {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func (s *Service) persistSignature(
	ctx context.Context,
	principal auth.Principal,
	entityType, entityID string,
	meaning Meaning,
	reason, payloadHash, parentID, auditAction string,
) (SignatureRecord, error) {
	sigID, err := newUUIDv4()
	if err != nil {
		return SignatureRecord{}, fmt.Errorf("генерация идентификатора подписи: %w", err)
	}
	signedAt := s.now().UTC().Truncate(time.Microsecond)

	canonicalPayload, err := json.Marshal(struct {
		ID                string    `json:"id"`
		SignerID          string    `json:"signer_id"`
		SignerFullName    string    `json:"signer_full_name"`
		SignerRole        auth.Role `json:"signer_role"`
		Meaning           Meaning   `json:"meaning"`
		Reason            string    `json:"reason"`
		EntityType        string    `json:"entity_type"`
		EntityID          string    `json:"entity_id"`
		PayloadHash       string    `json:"payload_hash"`
		SignedAtUTC       string    `json:"signed_at_utc"`
		ParentSignatureID string    `json:"parent_signature_id,omitempty"`
	}{
		ID:                sigID,
		SignerID:          principal.ID,
		SignerFullName:    principal.FullName,
		SignerRole:        principal.PrimaryRole(),
		Meaning:           meaning,
		Reason:            reason,
		EntityType:        entityType,
		EntityID:          entityID,
		PayloadHash:       payloadHash,
		SignedAtUTC:       signedAt.Format(time.RFC3339Nano),
		ParentSignatureID: parentID,
	})
	if err != nil {
		return SignatureRecord{}, err
	}

	rawSig, err := s.provider.Sign(ctx, canonicalPayload)
	if err != nil {
		return SignatureRecord{}, fmt.Errorf("криптографическая подпись записи 21 CFR Part 11: %w", err)
	}

	rec := SignatureRecord{
		ID:                sigID,
		SignerID:          principal.ID,
		SignerFullName:    principal.FullName,
		SignerRole:        principal.PrimaryRole(),
		Meaning:           meaning,
		Reason:            reason,
		EntityType:        entityType,
		EntityID:          entityID,
		PayloadHash:       payloadHash,
		SignedAtUTC:       signedAt,
		Signature:         base64.StdEncoding.EncodeToString(rawSig),
		KeyVersion:        s.provider.KeyVersion(),
		ParentSignatureID: parentID,
	}

	auditRec, err := s.auditSvc.RecordEvent(ctx, audit.EventInput{
		OccurredAt: signedAt,
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: entityType,
		EntityID:   entityID,
		Action:     auditAction,
		NewValue: map[string]any{
			"signature_id":        rec.ID,
			"meaning":             rec.Meaning,
			"payload_hash":        rec.PayloadHash,
			"key_version":         rec.KeyVersion,
			"parent_signature_id": rec.ParentSignatureID,
		},
		Reason: reason,
	})
	if err != nil {
		return SignatureRecord{}, fmt.Errorf("фиксация электронной подписи в audit_trail: %w", err)
	}
	rec.AuditRecordID = auditRec.Seq

	s.mu.Lock()
	if s.store != nil {
		if err := s.store.SaveSignature(ctx, rec); err != nil {
			s.mu.Unlock()
			return SignatureRecord{}, fmt.Errorf("сохранение электронной подписи: %w", err)
		}
	}
	s.records = append(s.records, rec)
	s.byID[rec.ID] = rec
	s.mu.Unlock()

	return rec, nil
}

func (s *Service) verifyReAuth(ctx context.Context, principal auth.Principal, proof string, confirmed bool) error {
	if strings.TrimSpace(proof) != "" {
		if s.directory == nil {
			return fmt.Errorf("%w: каталог повторной аутентификации не настроен", ErrReAuthRequired)
		}
		if _, err := s.directory.VerifyReAuth(ctx, principal.Login, proof); err != nil {
			return fmt.Errorf("%w: повторная аутентификация отклонена каталогом", ErrReAuthRequired)
		}
		return nil
	}

	if !confirmed {
		return fmt.Errorf("%w: отсутствует подтверждение повторной аутентификации", ErrReAuthRequired)
	}
	if principal.AuthTime.IsZero() {
		return fmt.Errorf("%w: в OIDC-сессии отсутствует отметка auth_time", ErrReAuthRequired)
	}
	age := s.now().UTC().Sub(principal.AuthTime.UTC())
	if age > s.reAuthMaxAge || age < -30*time.Second {
		return fmt.Errorf("%w: истекло окно свежести auth_time (%s)", ErrReAuthRequired, s.reAuthMaxAge)
	}
	return nil
}

func (s *Service) resolvePayloadHash(payload, payloadHash string) (string, error) {
	payloadHash = strings.ToLower(strings.TrimSpace(payloadHash))
	if payloadHash != "" {
		if len(payloadHash) != 64 {
			return "", fmt.Errorf("%w: payload_hash должен содержать 64 hex-символа SHA-256", ErrInvalidRequest)
		}
		if _, err := hex.DecodeString(payloadHash); err != nil {
			return "", fmt.Errorf("%w: некорректный hex-формат payload_hash", ErrInvalidRequest)
		}
		return payloadHash, nil
	}
	if strings.TrimSpace(payload) == "" {
		return "", fmt.Errorf("%w: необходимо передать payload или payload_hash", ErrInvalidRequest)
	}
	return s.provider.HashSHA256([]byte(payload)), nil
}

func (s *Service) auditRejection(ctx context.Context, principal auth.Principal, entityType, entityID, action, reason string) {
	if entityType == "" {
		entityType = "esignature"
	}
	if entityID == "" {
		entityID = "unknown"
	}
	_, _ = s.auditSvc.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  principal.ID,
		ActorLogin: principal.Login,
		ActorRole:  string(principal.PrimaryRole()),
		TerminalID: principal.TerminalID,
		ClientIP:   principal.ClientIP,
		EntityType: entityType,
		EntityID:   entityID,
		Action:     action,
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
