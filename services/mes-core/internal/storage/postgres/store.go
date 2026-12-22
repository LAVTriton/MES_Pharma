// Пакет postgres реализует слой постоянного хранения ядра MES_Pharma в PostgreSQL 16+
// с соблюдением принципа минимальных привилегий (роль mes_app) и неизменяемости ALCOA+.
package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
)

// Store управляет пулом подключений к PostgreSQL под ролью приложения mes_app.
type Store struct {
	pool *pgxpool.Pool
}

// Connect устанавливает пул подключений к PostgreSQL и проверяет доступность БД.
func Connect(ctx context.Context, databaseURL string) (*Store, error) {
	if strings.TrimSpace(databaseURL) == "" {
		return nil, errors.New("не задана строка подключения MES_DATABASE_URL")
	}
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("разбор MES_DATABASE_URL: %w", err)
	}
	cfg.MaxConns = 12
	cfg.MinConns = 1
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second

	connCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(connCtx, cfg)
	if err != nil {
		return nil, fmt.Errorf("создание пула PostgreSQL: %w", err)
	}
	if err := pool.Ping(connCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("проверка подключения к PostgreSQL (ping): %w", err)
	}
	return &Store{pool: pool}, nil
}

// Ping проверяет актуальную доступность PostgreSQL для /healthz и /readyz.
func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.pool == nil {
		return errors.New("пул PostgreSQL не инициализирован")
	}
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return s.pool.Ping(pingCtx)
}

// Close корректно закрывает пул подключений к PostgreSQL.
func (s *Store) Close() {
	if s != nil && s.pool != nil {
		s.pool.Close()
	}
}

// Pool возвращает нижележащий пул (для интеграционных тестов).
func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}

// AuditRepository возвращает адаптер audit.Repository для таблицы mes.audit_trail.
func (s *Store) AuditRepository() *AuditRepository {
	return &AuditRepository{pool: s.pool}
}

// AnchorSink возвращает адаптер audit.AnchorSink для записи якорей в mes.audit_anchor.
func (s *Store) AnchorSink() *AnchorSink {
	return &AnchorSink{pool: s.pool}
}

// AuditRepository реализует неизменяемое хранилище mes.audit_trail поверх pgxpool.
type AuditRepository struct {
	pool *pgxpool.Pool
}

// Append выполняет сериализованную транзакционную вставку записи в mes.audit_trail (INSERT only).
func (r *AuditRepository) Append(ctx context.Context, build func(seq int64, prevHash string) (audit.AuditRecord, error)) (audit.AuditRecord, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return audit.AuditRecord{}, fmt.Errorf("начало транзакции audit_trail: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('mes.audit_trail'))`); err != nil {
		return audit.AuditRecord{}, fmt.Errorf("блокировка последовательности audit_trail: %w", err)
	}

	var lastSeq int64
	var prevHash string
	err = tx.QueryRow(ctx, `SELECT seq, record_hash FROM mes.audit_trail ORDER BY seq DESC LIMIT 1`).Scan(&lastSeq, &prevHash)
	if errors.Is(err, pgx.ErrNoRows) {
		lastSeq = 0
		prevHash = audit.GenesisHash
	} else if err != nil {
		return audit.AuditRecord{}, fmt.Errorf("чтение последней записи mes.audit_trail: %w", err)
	}

	rec, err := build(lastSeq+1, prevHash)
	if err != nil {
		return audit.AuditRecord{}, err
	}

	var oldVal, newVal any
	if len(rec.OldValue) > 0 {
		oldVal = string(rec.OldValue)
	}
	if len(rec.NewValue) > 0 {
		newVal = string(rec.NewValue)
	}

	var clientIP any
	if ip := normalizeIPForInet(rec.ClientIP); ip != "" {
		clientIP = ip
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO mes.audit_trail (
			seq, occurred_at, actor_guid, actor_login, actor_role, terminal_id, client_ip,
			entity_type, entity_id, action, old_value, new_value, reason,
			prev_hash, record_hash, signature, key_version, crypto_provider, external_anchor_ref
		) VALUES ($1,$2,$3::uuid,$4,$5,$6,$7::inet,$8,$9,$10,$11::jsonb,$12::jsonb,$13,$14,$15,$16,$17,$18,$19)`,
		rec.Seq,
		rec.OccurredAt.UTC().Truncate(time.Microsecond),
		normalizeActorUUID(rec.ActorGUID),
		rec.ActorLogin,
		rec.ActorRole,
		rec.TerminalID,
		clientIP,
		rec.EntityType,
		rec.EntityID,
		rec.Action,
		oldVal,
		newVal,
		nullStr(rec.Reason),
		rec.PrevHash,
		rec.RecordHash,
		rec.Signature,
		rec.KeyVersion,
		rec.CryptoProvider,
		nullStr(rec.ExternalAnchorRef),
	)
	if err != nil {
		return audit.AuditRecord{}, fmt.Errorf("вставка в mes.audit_trail: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return audit.AuditRecord{}, fmt.Errorf("фиксация транзакции audit_trail: %w", err)
	}
	return rec, nil
}

// List возвращает записи журнала аудита в обратном хронологическом порядке с фильтрацией.
func (r *AuditRepository) List(ctx context.Context, filter audit.Filter) ([]audit.AuditRecord, int, error) {
	var total int
	err := r.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM mes.audit_trail
		WHERE ($1 = '' OR LOWER(entity_type) = LOWER($1))
		  AND ($2 = '' OR LOWER(actor_guid::text) = LOWER($2) OR LOWER(actor_login) = LOWER($2))
		  AND ($3 = '' OR LOWER(action) = LOWER($3))`,
		filter.EntityType, filter.ActorID, filter.Action,
	).Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("подсчёт записей mes.audit_trail: %w", err)
	}

	rows, err := r.pool.Query(ctx, `
		SELECT seq, occurred_at, actor_guid::text, actor_login, actor_role,
		       COALESCE(terminal_id, ''), COALESCE(HOST(client_ip), ''),
		       entity_type, entity_id, action, old_value::text, new_value::text,
		       COALESCE(reason, ''), prev_hash, record_hash, signature, key_version,
		       crypto_provider, COALESCE(external_anchor_ref, '')
		FROM mes.audit_trail
		WHERE ($1 = '' OR LOWER(entity_type) = LOWER($1))
		  AND ($2 = '' OR LOWER(actor_guid::text) = LOWER($2) OR LOWER(actor_login) = LOWER($2))
		  AND ($3 = '' OR LOWER(action) = LOWER($3))
		ORDER BY seq DESC
		LIMIT $4 OFFSET $5`,
		filter.EntityType, filter.ActorID, filter.Action, filter.Limit, filter.Offset,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("чтение mes.audit_trail: %w", err)
	}
	defer rows.Close()

	out := make([]audit.AuditRecord, 0, filter.Limit)
	for rows.Next() {
		rec, sErr := scanAuditRow(rows)
		if sErr != nil {
			return nil, 0, sErr
		}
		out = append(out, rec)
	}
	return out, total, rows.Err()
}

// All возвращает полную цепочку mes.audit_trail по возрастанию seq для криптографической верификации.
func (r *AuditRepository) All(ctx context.Context) ([]audit.AuditRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT seq, occurred_at, actor_guid::text, actor_login, actor_role,
		       COALESCE(terminal_id, ''), COALESCE(HOST(client_ip), ''),
		       entity_type, entity_id, action, old_value::text, new_value::text,
		       COALESCE(reason, ''), prev_hash, record_hash, signature, key_version,
		       crypto_provider, COALESCE(external_anchor_ref, '')
		FROM mes.audit_trail
		ORDER BY seq ASC`)
	if err != nil {
		return nil, fmt.Errorf("чтение полной цепочки mes.audit_trail: %w", err)
	}
	defer rows.Close()

	var out []audit.AuditRecord
	for rows.Next() {
		rec, sErr := scanAuditRow(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func scanAuditRow(rows pgx.Rows) (audit.AuditRecord, error) {
	var rec audit.AuditRecord
	var oldVal, newVal *string
	if err := rows.Scan(
		&rec.Seq, &rec.OccurredAt, &rec.ActorGUID, &rec.ActorLogin, &rec.ActorRole,
		&rec.TerminalID, &rec.ClientIP, &rec.EntityType, &rec.EntityID, &rec.Action,
		&oldVal, &newVal, &rec.Reason, &rec.PrevHash, &rec.RecordHash, &rec.Signature,
		&rec.KeyVersion, &rec.CryptoProvider, &rec.ExternalAnchorRef,
	); err != nil {
		return audit.AuditRecord{}, err
	}
	rec.OccurredAt = rec.OccurredAt.UTC()
	if oldVal != nil {
		rec.OldValue = []byte(*oldVal)
	}
	if newVal != nil {
		rec.NewValue = []byte(*newVal)
	}
	return rec, nil
}

// AnchorSink фиксирует якорение записей журнала аудита в append-only таблицу mes.audit_anchor.
type AnchorSink struct {
	pool *pgxpool.Pool
}

// Anchor создаёт запись в mes.audit_anchor для очередной подтверждённой записи аудита.
func (a *AnchorSink) Anchor(ctx context.Context, rec audit.AuditRecord) (string, error) {
	ref := fmt.Sprintf("pg-anchor:seq-%d", rec.Seq)
	var auditID int64
	err := a.pool.QueryRow(ctx, `SELECT id FROM mes.audit_trail WHERE seq = $1`, rec.Seq).Scan(&auditID)
	if err != nil {
		return ref, nil
	}
	_, err = a.pool.Exec(ctx, `
		INSERT INTO mes.audit_anchor (from_record_id, to_record_id, root_hash, signature, key_version, external_ref)
		VALUES ($1, $1, $2, $3, $4, $5)`,
		auditID, rec.RecordHash, rec.Signature, rec.KeyVersion, ref,
	)
	if err != nil {
		return "", fmt.Errorf("запись якоря в mes.audit_anchor: %w", err)
	}
	return ref, nil
}

func (s *Store) resolveAuditID(ctx context.Context, seq int64) *int64 {
	if seq <= 0 {
		return nil
	}
	var id int64
	if err := s.pool.QueryRow(ctx, `SELECT id FROM mes.audit_trail WHERE seq = $1`, seq).Scan(&id); err != nil {
		return nil
	}
	return &id
}

func nullStr(v string) *string {
	t := strings.TrimSpace(v)
	if t == "" {
		return nil
	}
	return &t
}

func normalizeIPForInet(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	if ip := net.ParseIP(s); ip != nil {
		return ip.String()
	}
	return ""
}

const systemActorUUID = "00000000-0000-4000-8000-000000000000"

func normalizeActorUUID(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) == 36 && s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-' {
		return s
	}
	return systemActorUUID
}

func fallbackUniqueKey(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%d-%s", prefix, time.Now().UTC().UnixNano(), hex.EncodeToString(b[:]))
}
