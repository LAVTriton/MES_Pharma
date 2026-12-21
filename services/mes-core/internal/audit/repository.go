package audit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Repository определяет потокобезопасное append-only хранилище журнала аудита.
type Repository interface {
	Append(ctx context.Context, build func(seq int64, prevHash string) (AuditRecord, error)) (AuditRecord, error)
	List(ctx context.Context, filter Filter) ([]AuditRecord, int, error)
	All(ctx context.Context) ([]AuditRecord, error)
}

// MemoryRepository — потокобезопасное in-memory хранилище для DEV и модульных тестов.
type MemoryRepository struct {
	mu      sync.RWMutex
	records []AuditRecord
}

// NewMemoryRepository создаёт пустое хранилище журнала аудита в памяти.
func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{}
}

// Append атомарно выделяет очередной seq, передаёт prevHash и сохраняет сформированную запись.
func (m *MemoryRepository) Append(ctx context.Context, build func(seq int64, prevHash string) (AuditRecord, error)) (AuditRecord, error) {
	if err := ctx.Err(); err != nil {
		return AuditRecord{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	seq := int64(len(m.records)) + 1
	prevHash := GenesisHash
	if len(m.records) > 0 {
		prevHash = m.records[len(m.records)-1].RecordHash
	}

	rec, err := build(seq, prevHash)
	if err != nil {
		return AuditRecord{}, err
	}
	m.records = append(m.records, cloneRecord(rec))
	return cloneRecord(rec), nil
}

// List возвращает записи в обратном хронологическом порядке с фильтрацией и пагинацией.
func (m *MemoryRepository) List(ctx context.Context, filter Filter) ([]AuditRecord, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	matched := make([]AuditRecord, 0, len(m.records))
	for i := len(m.records) - 1; i >= 0; i-- {
		rec := m.records[i]
		if filter.EntityType != "" && !strings.EqualFold(rec.EntityType, filter.EntityType) {
			continue
		}
		if filter.ActorID != "" &&
			!strings.EqualFold(rec.ActorGUID, filter.ActorID) &&
			!strings.EqualFold(rec.ActorLogin, filter.ActorID) {
			continue
		}
		if filter.Action != "" && !strings.EqualFold(rec.Action, filter.Action) {
			continue
		}
		matched = append(matched, cloneRecord(rec))
	}

	total := len(matched)
	if filter.Offset >= total {
		return []AuditRecord{}, total, nil
	}
	end := filter.Offset + filter.Limit
	if end > total {
		end = total
	}
	return matched[filter.Offset:end], total, nil
}

// All возвращает все записи в порядке возрастания seq для верификации цепочки.
func (m *MemoryRepository) All(ctx context.Context) ([]AuditRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]AuditRecord, len(m.records))
	for i, r := range m.records {
		out[i] = cloneRecord(r)
	}
	return out, nil
}

func cloneRecord(r AuditRecord) AuditRecord {
	c := r
	if r.OldValue != nil {
		c.OldValue = append([]byte(nil), r.OldValue...)
	}
	if r.NewValue != nil {
		c.NewValue = append([]byte(nil), r.NewValue...)
	}
	return c
}

// SQLRepository — адаптер PostgreSQL для неизменяемой таблицы mes.audit_trail.
type SQLRepository struct {
	db *sql.DB
}

// NewSQLRepository создаёт SQL-репозиторий поверх *sql.DB (PostgreSQL 16+).
func NewSQLRepository(db *sql.DB) (*SQLRepository, error) {
	if db == nil {
		return nil, errors.New("не передано подключение к БД")
	}
	return &SQLRepository{db: db}, nil
}

// Append выполняет транзакционную вставку записи с блокировкой последовательности цепочки.
func (r *SQLRepository) Append(ctx context.Context, build func(seq int64, prevHash string) (AuditRecord, error)) (AuditRecord, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return AuditRecord{}, fmt.Errorf("начало транзакции audit_trail: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var lastSeq int64
	var prevHash string
	err = tx.QueryRowContext(ctx,
		`SELECT seq, record_hash FROM mes.audit_trail ORDER BY seq DESC LIMIT 1`,
	).Scan(&lastSeq, &prevHash)
	if errors.Is(err, sql.ErrNoRows) {
		lastSeq = 0
		prevHash = GenesisHash
	} else if err != nil {
		return AuditRecord{}, fmt.Errorf("чтение последнего хеша audit_trail: %w", err)
	}

	rec, err := build(lastSeq+1, prevHash)
	if err != nil {
		return AuditRecord{}, err
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO mes.audit_trail (
			seq, occurred_at, actor_guid, actor_login, actor_role, terminal_id, client_ip,
			entity_type, entity_id, action, old_value, new_value, reason,
			prev_hash, record_hash, signature, key_version, crypto_provider, external_anchor_ref
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11, $12, $13,
			$14, $15, $16, $17, $18, $19
		)`,
		rec.Seq, rec.OccurredAt.UTC(), rec.ActorGUID, rec.ActorLogin, rec.ActorRole, rec.TerminalID, rec.ClientIP,
		rec.EntityType, rec.EntityID, rec.Action, nullableJSON(rec.OldValue), nullableJSON(rec.NewValue), rec.Reason,
		rec.PrevHash, rec.RecordHash, rec.Signature, rec.KeyVersion, rec.CryptoProvider, rec.ExternalAnchorRef,
	)
	if err != nil {
		return AuditRecord{}, fmt.Errorf("запись в mes.audit_trail: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return AuditRecord{}, fmt.Errorf("фиксация транзакции audit_trail: %w", err)
	}
	return rec, nil
}

// List возвращает записи из mes.audit_trail с фильтрацией.
func (r *SQLRepository) List(ctx context.Context, filter Filter) ([]AuditRecord, int, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT seq, occurred_at, actor_guid, actor_login, actor_role, terminal_id, client_ip,
		       entity_type, entity_id, action, old_value, new_value, reason,
		       prev_hash, record_hash, signature, key_version, crypto_provider, external_anchor_ref
		FROM mes.audit_trail
		WHERE ($1 = '' OR entity_type = $1)
		  AND ($2 = '' OR actor_guid = $2 OR actor_login = $2)
		  AND ($3 = '' OR action = $3)
		ORDER BY seq DESC
		LIMIT $4 OFFSET $5`,
		filter.EntityType, filter.ActorID, filter.Action, filter.Limit, filter.Offset,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("выборка из mes.audit_trail: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var out []AuditRecord
	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, len(out), nil
}

// All возвращает все записи mes.audit_trail в порядке возрастания seq.
func (r *SQLRepository) All(ctx context.Context) ([]AuditRecord, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT seq, occurred_at, actor_guid, actor_login, actor_role, terminal_id, client_ip,
		       entity_type, entity_id, action, old_value, new_value, reason,
		       prev_hash, record_hash, signature, key_version, crypto_provider, external_anchor_ref
		FROM mes.audit_trail
		ORDER BY seq ASC`)
	if err != nil {
		return nil, fmt.Errorf("чтение полной цепочки mes.audit_trail: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var out []AuditRecord
	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func scanRecord(rows *sql.Rows) (AuditRecord, error) {
	var rec AuditRecord
	var oldVal, newVal sql.NullString
	var reason, anchorRef sql.NullString
	if err := rows.Scan(
		&rec.Seq, &rec.OccurredAt, &rec.ActorGUID, &rec.ActorLogin, &rec.ActorRole, &rec.TerminalID, &rec.ClientIP,
		&rec.EntityType, &rec.EntityID, &rec.Action, &oldVal, &newVal, &reason,
		&rec.PrevHash, &rec.RecordHash, &rec.Signature, &rec.KeyVersion, &rec.CryptoProvider, &anchorRef,
	); err != nil {
		return AuditRecord{}, err
	}
	if oldVal.Valid {
		rec.OldValue = []byte(oldVal.String)
	}
	if newVal.Valid {
		rec.NewValue = []byte(newVal.String)
	}
	if reason.Valid {
		rec.Reason = reason.String
	}
	if anchorRef.Valid {
		rec.ExternalAnchorRef = anchorRef.String
	}
	return rec, nil
}

func nullableJSON(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}
