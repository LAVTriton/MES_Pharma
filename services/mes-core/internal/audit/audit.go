// Пакет audit реализует модель неизменяемого журнала аудита (ALCOA+, 21 CFR Part 11).
package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

// AuditRecord — запись журнала аудита. Записи только добавляются (append-only).
type AuditRecord struct {
	ID                int64           `json:"id"`
	OccurredAt        time.Time       `json:"occurred_at"`
	ActorGUID         string          `json:"actor_guid"`
	ActorLogin        string          `json:"actor_login"`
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
	ExternalAnchorRef string          `json:"external_anchor_ref,omitempty"`
}

// ComputeHash вычисляет SHA-256 над каноническим представлением записи и хешем предыдущей записи.
func (r AuditRecord) ComputeHash() (string, error) {
	c := r
	c.ID = 0
	c.RecordHash = ""
	c.ExternalAnchorRef = ""
	c.OccurredAt = r.OccurredAt.UTC()
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Writer добавляет записи в журнал аудита.
type Writer interface {
	Append(ctx context.Context, rec AuditRecord) (AuditRecord, error)
}

// Anchor выполняет внешнее якорение хешей (SIEM / WORM-архив).
type Anchor interface {
	AnchorRoot(ctx context.Context, rootHash string) (ref string, err error)
}
