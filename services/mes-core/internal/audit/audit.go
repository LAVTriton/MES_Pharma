// Пакет audit реализует неизменяемый журнал аудита (ALCOA+, FDA 21 CFR Part 11, GMP Annex 11)
// с криптографической хеш-цепочкой SHA-256, электронной подписью каждой записи и внешним якорением.
package audit

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
)

// GenesisHash — исходное значение prev_hash для первой записи цепочки аудита.
const GenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

// AuditRecord — неизменяемая запись журнала аудита (append-only).
type AuditRecord struct {
	Seq               int64           `json:"seq"`
	OccurredAt        time.Time       `json:"occurred_at"`
	ActorGUID         string          `json:"actor_guid"`
	ActorLogin        string          `json:"actor_login"`
	ActorRole         string          `json:"actor_role"`
	TerminalID        string          `json:"terminal_id"`
	ClientIP          string          `json:"client_ip"`
	EntityType        string          `json:"entity_type"`
	EntityID          string          `json:"entity_id"`
	Action            string          `json:"action"`
	OldValue          json.RawMessage `json:"old_value,omitempty"`
	NewValue          json.RawMessage `json:"new_value,omitempty"`
	Reason            string          `json:"reason,omitempty"`
	PrevHash          string          `json:"prev_hash"`
	RecordHash        string          `json:"record_hash"`
	Signature         string          `json:"signature"`
	KeyVersion        string          `json:"key_version"`
	CryptoProvider    string          `json:"crypto_provider"`
	ExternalAnchorRef string          `json:"external_anchor_ref,omitempty"`
}

// EventInput — входные данные прикладного события для записи в журнал аудита.
type EventInput struct {
	OccurredAt time.Time
	ActorGUID  string
	ActorLogin string
	ActorRole  string
	TerminalID string
	ClientIP   string
	EntityType string
	EntityID   string
	Action     string
	OldValue   any
	NewValue   any
	Reason     string
}

// Filter задаёт параметры выборки записей журнала аудита.
type Filter struct {
	EntityType string
	ActorID    string
	Action     string
	Limit      int
	Offset     int
}

// VerificationReport — результат проверки целостности цепочки журнала аудита.
type VerificationReport struct {
	Valid             bool      `json:"valid"`
	CheckedRecords    int       `json:"checked_records"`
	FirstCorruptedSeq int64     `json:"first_corrupted_seq,omitempty"`
	FailureReason     string    `json:"failure_reason,omitempty"`
	HeadHash          string    `json:"head_hash"`
	VerifiedAtUTC     time.Time `json:"verified_at_utc"`
}

// canonicalRecord — детерминированная структура для расчёта хеша записи.
type canonicalRecord struct {
	Seq        int64           `json:"seq"`
	OccurredAt string          `json:"occurred_at"`
	ActorGUID  string          `json:"actor_guid"`
	ActorLogin string          `json:"actor_login"`
	ActorRole  string          `json:"actor_role"`
	TerminalID string          `json:"terminal_id"`
	ClientIP   string          `json:"client_ip"`
	EntityType string          `json:"entity_type"`
	EntityID   string          `json:"entity_id"`
	Action     string          `json:"action"`
	OldValue   json.RawMessage `json:"old_value,omitempty"`
	NewValue   json.RawMessage `json:"new_value,omitempty"`
	Reason     string          `json:"reason,omitempty"`
	PrevHash   string          `json:"prev_hash"`
}

// ComputeHash вычисляет SHA-256 над каноническим представлением записи и prev_hash.
func (r AuditRecord) ComputeHash() (string, error) {
	oldNorm, err := normalizeRawJSON(r.OldValue)
	if err != nil {
		return "", fmt.Errorf("нормализация old_value: %w", err)
	}
	newNorm, err := normalizeRawJSON(r.NewValue)
	if err != nil {
		return "", fmt.Errorf("нормализация new_value: %w", err)
	}
	cr := canonicalRecord{
		Seq:        r.Seq,
		OccurredAt: r.OccurredAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano),
		ActorGUID:  r.ActorGUID,
		ActorLogin: r.ActorLogin,
		ActorRole:  r.ActorRole,
		TerminalID: r.TerminalID,
		ClientIP:   r.ClientIP,
		EntityType: r.EntityType,
		EntityID:   r.EntityID,
		Action:     r.Action,
		OldValue:   oldNorm,
		NewValue:   newNorm,
		Reason:     r.Reason,
		PrevHash:   r.PrevHash,
	}
	raw, err := json.Marshal(cr)
	if err != nil {
		return "", fmt.Errorf("каноническая сериализация записи аудита: %w", err)
	}
	return crypto.HashSHA256Hex(raw), nil
}

// SignaturePayload формирует детерминированный байтовый буфер, подписываемый криптопровайдером.
func (r AuditRecord) SignaturePayload() []byte {
	return []byte(fmt.Sprintf("%d|%s|%s|%s",
		r.Seq,
		r.OccurredAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano),
		r.PrevHash,
		r.RecordHash,
	))
}

func normalizeRawJSON(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var parsed any
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(parsed)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(canonical), nil
}

// Service управляет записью, чтением, внешним якорением и верификацией журнала аудита.
type Service struct {
	repo     Repository
	provider crypto.Provider
	anchor   AnchorSink
	now      func() time.Time
}

// NewService создаёт сервис журнала аудита.
func NewService(repo Repository, provider crypto.Provider, anchor AnchorSink) (*Service, error) {
	if repo == nil {
		return nil, errors.New("не задан репозиторий журнала аудита")
	}
	if provider == nil {
		return nil, errors.New("не задан криптопровайдер для журнала аудита")
	}
	if anchor == nil {
		anchor = NoopAnchorSink{}
	}
	return &Service{
		repo:     repo,
		provider: provider,
		anchor:   anchor,
		now:      func() time.Time { return time.Now().UTC() },
	}, nil
}

// RecordEvent формирует, подписывает, сохраняет и якорит новую запись журнала аудита.
func (s *Service) RecordEvent(ctx context.Context, in EventInput) (AuditRecord, error) {
	if strings.TrimSpace(in.EntityType) == "" || strings.TrimSpace(in.EntityID) == "" || strings.TrimSpace(in.Action) == "" {
		return AuditRecord{}, errors.New("обязательные поля audit_trail (entity_type, entity_id, action) не заполнены")
	}
	occurredAt := in.OccurredAt.UTC().Truncate(time.Microsecond)
	if occurredAt.IsZero() {
		occurredAt = s.now().UTC().Truncate(time.Microsecond)
	}
	oldRaw, err := marshalOptionalJSON(in.OldValue)
	if err != nil {
		return AuditRecord{}, fmt.Errorf("сериализация old_value: %w", err)
	}
	newRaw, err := marshalOptionalJSON(in.NewValue)
	if err != nil {
		return AuditRecord{}, fmt.Errorf("сериализация new_value: %w", err)
	}

	actorGUID := in.ActorGUID
	if actorGUID == "" {
		actorGUID = "system"
	}
	actorLogin := in.ActorLogin
	if actorLogin == "" {
		actorLogin = "system"
	}
	actorRole := in.ActorRole
	if actorRole == "" {
		actorRole = "system"
	}
	terminalID := in.TerminalID
	if terminalID == "" {
		terminalID = "server"
	}
	clientIP := strings.TrimSpace(in.ClientIP)
	if host, _, err := net.SplitHostPort(clientIP); err == nil {
		clientIP = host
	}
	if clientIP == "" {
		clientIP = "127.0.0.1"
	}

	rec, err := s.repo.Append(ctx, func(seq int64, prevHash string) (AuditRecord, error) {
		r := AuditRecord{
			Seq:            seq,
			OccurredAt:     occurredAt,
			ActorGUID:      actorGUID,
			ActorLogin:     actorLogin,
			ActorRole:      actorRole,
			TerminalID:     terminalID,
			ClientIP:       clientIP,
			EntityType:     in.EntityType,
			EntityID:       in.EntityID,
			Action:         in.Action,
			OldValue:       oldRaw,
			NewValue:       newRaw,
			Reason:         in.Reason,
			PrevHash:       prevHash,
			KeyVersion:     s.provider.KeyVersion(),
			CryptoProvider: s.provider.ProviderID(),
		}
		h, err := r.ComputeHash()
		if err != nil {
			return AuditRecord{}, err
		}
		r.RecordHash = h

		sig, err := s.provider.Sign(ctx, r.SignaturePayload())
		if err != nil {
			return AuditRecord{}, fmt.Errorf("подпись записи аудита: %w", err)
		}
		r.Signature = base64.StdEncoding.EncodeToString(sig)

		ref, err := s.anchor.Anchor(ctx, r)
		if err != nil {
			return AuditRecord{}, fmt.Errorf("внешнее якорение записи аудита: %w", err)
		}
		r.ExternalAnchorRef = ref
		return r, nil
	})
	if err != nil {
		return AuditRecord{}, err
	}
	return rec, nil
}

// List возвращает отфильтрованный список записей журнала аудита и общее число совпадений.
func (s *Service) List(ctx context.Context, filter Filter) ([]AuditRecord, int, error) {
	if filter.Limit <= 0 {
		filter.Limit = 50
	}
	if filter.Limit > 500 {
		filter.Limit = 500
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	return s.repo.List(ctx, filter)
}

// VerifyChain выполняет полную проверку непрерывности seq, совпадения prev_hash,
// пересчёт SHA-256 и верификацию криптографической подписи каждой записи цепочки.
func (s *Service) VerifyChain(ctx context.Context) (VerificationReport, error) {
	records, err := s.repo.All(ctx)
	if err != nil {
		return VerificationReport{}, err
	}
	report := VerificationReport{
		Valid:          true,
		CheckedRecords: len(records),
		HeadHash:       GenesisHash,
		VerifiedAtUTC:  s.now().UTC(),
	}

	expectedPrev := GenesisHash
	var expectedSeq int64 = 1

	for _, rec := range records {
		if rec.Seq != expectedSeq {
			report.Valid = false
			report.FirstCorruptedSeq = rec.Seq
			report.FailureReason = fmt.Sprintf("нарушение последовательности seq: ожидалось %d, получено %d", expectedSeq, rec.Seq)
			return report, nil
		}
		if rec.PrevHash != expectedPrev {
			report.Valid = false
			report.FirstCorruptedSeq = rec.Seq
			report.FailureReason = fmt.Sprintf("разрыв хеш-цепочки на записи seq=%d: несоответствие prev_hash", rec.Seq)
			return report, nil
		}
		computed, err := rec.ComputeHash()
		if err != nil {
			report.Valid = false
			report.FirstCorruptedSeq = rec.Seq
			report.FailureReason = fmt.Sprintf("ошибка пересчёта хеша записи seq=%d: %v", rec.Seq, err)
			return report, nil
		}
		if computed != rec.RecordHash {
			report.Valid = false
			report.FirstCorruptedSeq = rec.Seq
			report.FailureReason = fmt.Sprintf("подмена содержимого или record_hash на записи seq=%d", rec.Seq)
			return report, nil
		}
		sigBytes, err := base64.StdEncoding.DecodeString(rec.Signature)
		if err != nil || len(sigBytes) == 0 {
			report.Valid = false
			report.FirstCorruptedSeq = rec.Seq
			report.FailureReason = fmt.Sprintf("некорректный формат криптоподписи на записи seq=%d", rec.Seq)
			return report, nil
		}
		if err := s.provider.Verify(ctx, rec.SignaturePayload(), sigBytes); err != nil {
			report.Valid = false
			report.FirstCorruptedSeq = rec.Seq
			report.FailureReason = fmt.Sprintf("недействительная криптографическая подпись на записи seq=%d", rec.Seq)
			return report, nil
		}
		expectedPrev = rec.RecordHash
		report.HeadHash = rec.RecordHash
		expectedSeq++
	}
	return report, nil
}

func marshalOptionalJSON(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	if raw, ok := v.(json.RawMessage); ok {
		return normalizeRawJSON(raw)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return normalizeRawJSON(b)
}
